import 'package:flutter/material.dart';
import 'package:provider/provider.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:uuid/uuid.dart';

import '../client.dart';
import '../models.dart';
import '../providers.dart';
import '../store.dart';
import '../widgets/composer.dart';
import 'session.dart' show effortLabel;

class NewSessionScreen extends StatefulWidget {
  const NewSessionScreen({super.key, required this.client, this.resume, this.allowMachinePick = false});
  final DaemonClient client;
  final Session? resume;
  /// Show a machine selector (unified home with several machines).
  final bool allowMachinePick;
  @override
  State<NewSessionScreen> createState() => NewSessionScreenState();
}

class NewSessionScreenState extends State<NewSessionScreen> {
  /// Puts the keyboard away. A selector's menu opens over the form, and
  /// with the keyboard up it would open under it.
  static void _dropKeyboard() => FocusManager.instance.primaryFocus?.unfocus();

  Widget _machinePicker(BuildContext context) {
    final store = context.watch<AppStore>();
    return Padding(
      padding: const EdgeInsets.only(bottom: 16),
      child: DropdownButtonFormField<String>(
        onTap: _dropKeyboard,
        initialValue: _client.info.id,
        decoration: const InputDecoration(labelText: 'Machine'),
        items: [
          for (final d in store.daemons)
            DropdownMenuItem(
              value: d.id,
              enabled: store.clients[d.id]?.online == true,
              child: Text('${d.displayName}${store.clients[d.id]?.online == true ? '' : '  (offline)'}', style: TextStyle(color: store.clients[d.id]?.online == true ? null : Theme.of(context).colorScheme.outline)),
            ),
        ],
        onChanged: (id) {
          final d = store.daemons.where((x) => x.id == id).firstOrNull;
          if (d == null) return;
          setState(() => _client = store.clientFor(d));
          _load();
        },
      ),
    );
  }

  late DaemonClient _client = widget.client;
  List<Repo>? _repos;
  Repo? _repo;
  /// The agent to start; '' until the machine's list is known.
  String _provider = '';

  /// The permission mode to start in; '' for the agent's own default.
  String _mode = '';

  /// The model to start on: '' for the agent's own default, [_customModel]
  /// for a name typed by hand, otherwise a model id from the daemon's list.
  String _model = '';
  static const _customModel = '\u0000custom';

  /// Starts the value of a service's heading in the model list, which is
  /// shown but cannot be chosen.
  static const _groupHeader = '\u0000group:';
  final _modelName = TextEditingController();

  /// The reasoning effort; '' for the agent's own default.
  String _effort = '';

  /// Files to hand to the new session with its first prompt.
  final List<LocalFile> _files = [];

  /// What the Start button says while the files go up.
  String? _uploading;

  /// Attaches [file] as if it had been picked; for tests, which cannot
  /// drive the platform pickers.
  @visibleForTesting
  void attachForTest(LocalFile file) => setState(() => _files.add(file));

  /// Whether files can be attached here: the machine takes them before a
  /// session exists, and this is a new session, not a resumed one.
  bool get _canAttach => widget.resume == null && _client.filesHttp;

  Future<void> _attach() async {
    final messenger = ScaffoldMessenger.of(context);
    try {
      final picked = await pickAttachments(context, anyFile: true);
      if (!mounted || picked.isEmpty) return;
      picked.removeWhere((f) => f.size <= 0);
      final room = maxAttachments - _files.length;
      setState(() => _files.addAll(picked.take(room)));
      if (picked.length > room) messenger.showSnackBar(SnackBar(content: Text('A session starts with at most $maxAttachments files; ${picked.length - room} left out.')));
    } catch (e) {
      messenger.showSnackBar(SnackBar(content: Text('$e')));
    }
  }

  /// Bumped when the remembered choice arrives, so the two dropdowns are
  /// rebuilt with it.
  int _choiceGen = 0;
  final _prompt = TextEditingController();
  String? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _modelName.dispose();
    _prompt.dispose();
    super.dispose();
  }

  /// The terminal chosen on this screen; empty for the machine's default.
  String _terminal = '';

  /// The terminal the session starts in: the one chosen, while this machine
  /// can start a session in it, else the machine's default. Empty for a
  /// daemon that does not list its terminals (tmux).
  String get _terminalId => _client.startableTerminals.any((t) => t.id == _terminal) ? _terminal : _client.defaultTerminal;

  String _terminalKey() => 'new_session.terminal.${_client.info.id}';

  Future<void> _pickTerminal(String id) async {
    setState(() => _terminal = id);
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_terminalKey(), id);
  }

  static String _modelKey(String provider) => 'new_session.model.$provider';
  static String _effortKey(String provider) => 'new_session.effort.$provider';

  /// Reads the model and effort last started with for the chosen agent.
  Future<void> _recall() async {
    final provider = _provider;
    if (provider.isEmpty || widget.resume != null) return;
    String model = '', effort = '';
    try {
      final prefs = await SharedPreferences.getInstance();
      model = prefs.getString(_modelKey(provider)) ?? '';
      effort = prefs.getString(_effortKey(provider)) ?? '';
    } catch (_) {
      return;
    }
    if (!mounted || provider != _provider || (model.isEmpty && effort.isEmpty)) return;
    final models = _models;
    setState(() {
      if (models.isEmpty) {
        _model = '';
      } else if (model.isEmpty || models.any((m) => m.id == model)) {
        _model = model;
      } else {
        // A name typed by hand last time, or a model the list has dropped.
        _model = _customModel;
        _modelName.text = model;
      }
      _effort = _efforts.contains(effort) ? effort : '';
      _choiceGen++;
    });
  }

  Future<void> _remember(String provider, String model, String effort) async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_modelKey(provider), model);
      await prefs.setString(_effortKey(provider), effort);
    } catch (_) {}
  }

  Future<void> _load() async {
    setState(() {
      _repos = null;
      _repo = null;
      _error = null;
    });
    try {
      final r = await _client.repos();
      if (!mounted) return;
      setState(() {
        _repos = r;
        if (widget.resume != null) {
          _provider = widget.resume!.provider;
          _repo = r.where((x) => x.path == widget.resume!.cwd).firstOrNull;
        } else {
          if (r.isNotEmpty) _repo = r.first;
          // The agent last used in the repository, when this machine can
          // start it; otherwise the first one it can.
          final can = _client.startableProviders;
          final last = r.isNotEmpty ? r.first.lastProvider : '';
          if (can.any((p) => p.id == last)) {
            _provider = last;
          } else if (!can.any((p) => p.id == _provider)) {
            _provider = can.isNotEmpty ? can.first.id : '';
          }
          _mode = '';
          _model = '';
          _effort = '';
        }
      });
      await _recall();
      final prefs = await SharedPreferences.getInstance();
      final term = prefs.getString(_terminalKey()) ?? '';
      if (mounted) setState(() => _terminal = term);
    } catch (e) {
      if (mounted) setState(() => _error = '$e');
    }
  }

  /// Where the session runs: the repository picked, or for a resume the
  /// folder the session ran in. That folder need not be one the machine
  /// offers for new sessions (it lists repositories; a session started in
  /// the home folder ran in none), and the machine resumes a session where
  /// it ran.
  String get _dir {
    final cwd = widget.resume?.cwd ?? '';
    return cwd.isNotEmpty ? cwd : (_repo?.path ?? '');
  }

  /// The last part of a folder's path, to name it by.
  static String _folderName(String path) {
    final parts = path.split('/').where((p) => p.isNotEmpty).toList();
    return parts.isEmpty ? path : parts.last;
  }

  Future<void> _start() async {
    if (_dir.isEmpty) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    final model = _startModel, effort = _startEffort;
    try {
      // The files go up first, to a holding place on the machine; the
      // session is then started with their paths.
      final attachments = <String>[];
      final files = _canAttach ? List.of(_files) : const <LocalFile>[];
      for (final (i, f) in files.indexed) {
        final which = files.length == 1 ? f.name : '${i + 1} of ${files.length}';
        setState(() => _uploading = 'Sending $which…');
        attachments.add(await _client.sendFile(f, clientId: _uploadIds[f] ??= const Uuid().v4(), onProgress: (sent, total) {
          if (mounted && total > 0) setState(() => _uploading = 'Sending $which · ${(sent * 100 / total).round()}%');
        }));
      }
      if (mounted) setState(() => _uploading = null);
      final s = await _client.spawn(
        provider: _provider,
        dir: _dir,
        resume: widget.resume?.id,
        prompt: _prompt.text.trim(),
        permissionMode: _startMode,
        model: model,
        effort: effort,
        // Named only for a daemon that lists its terminals.
        terminal: _client.terminals.isEmpty ? null : _terminalId,
        attachments: attachments,
      );
      if (widget.resume == null) await _remember(_provider, model, effort);
      if (mounted) {
        context.read<AppStore>().markUsed(_client.info);
        Navigator.of(context).pop(s);
      }
    } catch (e) {
      setState(() => _error = '$e');
    } finally {
      if (mounted) {
        setState(() {
          _busy = false;
          _uploading = null;
        });
      }
    }
  }

  /// The id each file is uploaded under, so that pressing Start again
  /// after a failure does not store it twice.
  final Expando<String> _uploadIds = Expando();

  /// The modes the chosen agent can start in; the first is its default.
  List<String> get _modes => widget.resume != null ? const [] : _client.provider(_provider).caps.modes;

  /// The mode to ask for, or null to let the agent start in its default.
  String? get _startMode {
    final modes = _modes;
    if (_mode.isEmpty || !modes.contains(_mode) || _mode == modes.first) return null;
    return _mode;
  }

  /// The models the daemon offers for the chosen agent; empty when it sent
  /// none (an older daemon, or an agent it cannot ask), and on a resume.
  List<ModelInfo> get _models => widget.resume != null ? const [] : _client.provider(_provider).models;

  /// The efforts on offer: the chosen model's own when it lists any,
  /// otherwise the agent's.
  List<String> get _efforts {
    if (widget.resume != null) return const [];
    final own = _models.where((m) => m.id == _model).firstOrNull?.efforts ?? const <String>[];
    return own.isNotEmpty ? own : _client.provider(_provider).caps.efforts;
  }

  /// The model to ask for; '' lets the agent use its default.
  String get _startModel {
    if (_models.isEmpty) return '';
    return _model == _customModel ? _modelName.text.trim() : _model;
  }

  String get _startEffort => _efforts.contains(_effort) ? _effort : '';

  void _pick(String id) {
    setState(() {
      _provider = id;
      _mode = '';
      _model = '';
      _effort = '';
      _modelName.clear();
      _choiceGen++;
    });
    _recall();
  }

  /// The agent picker: the two-way switch while a machine offers one or two
  /// agents, chips that wrap once it offers more.
  Widget _providerPicker(List<ProviderInfo> can) {
    if (can.isEmpty) {
      return const Text('No agent CLI was found on this machine. Install one, or set its `binary` in the daemon config.');
    }
    final selected = can.any((p) => p.id == _provider) ? _provider : can.first.id;
    if (can.length <= 2) {
      return SegmentedButton<String>(
        segments: [for (final p in can) ButtonSegment(value: p.id, label: Text(p.product))],
        selected: {selected},
        onSelectionChanged: (s) => _pick(s.first),
      );
    }
    return Wrap(spacing: 8, runSpacing: 4, children: [
      for (final p in can) ChoiceChip(key: ValueKey('provider-${p.id}'), label: Text(p.product), selected: p.id == selected, onSelected: (_) => _pick(p.id), showCheckmark: false),
    ]);
  }

  /// What the mode list calls each mode when starting a session.
  static String _modeLabel(String mode) => switch (mode) {
        'default' => 'Manual (ask before each tool)',
        'plan' => 'Plan mode',
        'acceptEdits' || 'accept-edits' => 'Accept edits',
        'auto' => 'Auto mode',
        'interactive' => 'Interactive (ask before each tool)',
        'autopilot' => 'Autopilot',
        'build' => 'Build (ask as your rules say)',
        _ => PermissionMode.byValue(mode)?.label ?? mode,
      };

  /// A tap beside the fields puts the keyboard away, as on the session
  /// screen.
  @override
  Widget build(BuildContext context) => GestureDetector(behavior: HitTestBehavior.translucent, onTap: _dropKeyboard, child: _screen(context));

  Widget _screen(BuildContext context) {
    final can = _client.startableProviders;
    final modes = _modes;
    final models = _models;
    final efforts = _efforts;
    return Scaffold(
      appBar: AppBar(title: Text(widget.resume != null ? 'Resume session' : 'New session')),
      body: _repos == null && _error == null
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              // Dragging the form puts the keyboard away.
              keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
              padding: const EdgeInsets.all(16),
              children: [
                if (widget.allowMachinePick && widget.resume == null) _machinePicker(context),
                if (_error != null) Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                if (widget.resume == null) _providerPicker(can),
                const SizedBox(height: 16),
                if (widget.resume == null && _repos != null && _repos!.isEmpty) const Text('No repositories found. Set `workspaces` in the daemon config.'),
                if (widget.resume != null && _repo == null && _dir.isNotEmpty) ...[
                  // A session that ran outside every repository the machine
                  // offers is resumed where it ran.
                  InputDecorator(
                    key: const ValueKey('resume-folder'),
                    decoration: const InputDecoration(labelText: 'Folder'),
                    child: Text(_folderName(_dir), overflow: TextOverflow.ellipsis),
                  ),
                  Padding(padding: const EdgeInsets.only(top: 4), child: Text(_dir, style: Theme.of(context).textTheme.bodySmall)),
                ] else
                DropdownButtonFormField<Repo>(
                  onTap: _dropKeyboard,
                  key: ValueKey('repo-${_client.info.id}'),
                  initialValue: _repo,
                  isExpanded: true,
                  decoration: const InputDecoration(labelText: 'Repository'),
                  items: [for (final r in _repos ?? const <Repo>[]) DropdownMenuItem(value: r, child: Text('${r.name}${r.branch.isNotEmpty ? '  ·  ${r.branch}' : ''}', overflow: TextOverflow.ellipsis))],
                  onChanged: widget.resume != null ? null : (r) => setState(() => _repo = r),
                ),
                if (_repo != null) Padding(padding: const EdgeInsets.only(top: 4), child: Text(_repo!.path, style: Theme.of(context).textTheme.bodySmall)),
                const SizedBox(height: 16),
                if (modes.isNotEmpty)
                  DropdownButtonFormField<String>(
                    onTap: _dropKeyboard,
                    key: ValueKey('mode-$_provider'),
                    initialValue: modes.contains(_mode) ? _mode : modes.first,
                    decoration: const InputDecoration(labelText: 'Permission mode'),
                    items: [for (final m in modes) DropdownMenuItem(value: m, child: Text(_modeLabel(m)))],
                    onChanged: (v) => setState(() => _mode = v ?? ''),
                  ),
                if (models.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  DropdownButtonFormField<String>(
                    onTap: _dropKeyboard,
                    key: ValueKey('model-$_provider-$_choiceGen'),
                    initialValue: _model == _customModel || models.any((m) => m.id == _model) ? _model : '',
                    isExpanded: true,
                    decoration: const InputDecoration(labelText: 'Model'),
                    items: [
                      const DropdownMenuItem(value: '', child: Text('Agent default')),
                      // An agent that fronts several services lists each
                      // service's models under its name.
                      for (final (group, list) in modelGroups(models)) ...[
                        if (group.isNotEmpty)
                          DropdownMenuItem(
                            key: ValueKey('model-group-$group'),
                            value: '$_groupHeader$group',
                            enabled: false,
                            child: Text(group, style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: Theme.of(context).colorScheme.primary)),
                          ),
                        for (final m in list) DropdownMenuItem(value: m.id, child: Text(m.display, overflow: TextOverflow.ellipsis)),
                      ],
                      const DropdownMenuItem(value: _customModel, child: Text('Custom…')),
                    ],
                    onChanged: (v) => setState(() {
                      _model = v ?? '';
                      // An effort the new model does not take goes back to the default.
                      if (!_efforts.contains(_effort)) {
                        _effort = '';
                        _choiceGen++;
                      }
                    }),
                  ),
                  if (_model == _customModel)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: TextField(
                        key: const ValueKey('model-name'),
                        controller: _modelName,
                        autocorrect: false,
                        enableSuggestions: false,
                        decoration: InputDecoration(labelText: 'Model name', helperText: models.any((m) => m.group.isNotEmpty) ? 'As the agent names it: service/model' : "As the agent's own --model flag takes it"),
                      ),
                    ),
                ],
                if (efforts.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  DropdownButtonFormField<String>(
                    onTap: _dropKeyboard,
                    key: ValueKey('effort-$_provider-$_choiceGen'),
                    initialValue: efforts.contains(_effort) ? _effort : '',
                    decoration: const InputDecoration(labelText: 'Effort'),
                    items: [
                      const DropdownMenuItem(value: '', child: Text('Agent default')),
                      for (final e in efforts) DropdownMenuItem(value: e, child: Text(effortLabel(e))),
                    ],
                    onChanged: (v) => setState(() => _effort = v ?? ''),
                  ),
                ],
                const SizedBox(height: 16),
                TextField(controller: _prompt, minLines: 2, maxLines: 6, textCapitalization: TextCapitalization.sentences, decoration: const InputDecoration(labelText: 'First prompt (optional)', border: OutlineInputBorder())),
                if (_canAttach) ...[
                  const SizedBox(height: 8),
                  if (_files.isNotEmpty)
                    Wrap(spacing: 6, runSpacing: 2, children: [
                      for (final f in _files)
                        InputChip(
                          key: ValueKey('new-file-${f.name}'),
                          label: Text('${f.name} · ${compactBytes(f.size)}', overflow: TextOverflow.ellipsis),
                          onDeleted: _busy ? null : () => setState(() => _files.remove(f)),
                        ),
                    ]),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: TextButton.icon(
                      key: const ValueKey('new-attach'),
                      onPressed: _busy || _files.length >= maxAttachments ? null : _attach,
                      icon: const Icon(Icons.attach_file, size: 18),
                      label: Text(_files.isEmpty ? 'Attach files' : 'Attach more'),
                    ),
                  ),
                ],
                if (_client.startableTerminals.length > 1) ...[
                  const SizedBox(height: 16),
                  Text('Terminal', style: Theme.of(context).textTheme.labelLarge),
                  const SizedBox(height: 6),
                  SegmentedButton<String>(
                    key: const ValueKey('new-terminal'),
                    showSelectedIcon: false,
                    segments: [for (final t in _client.startableTerminals) ButtonSegment(value: t.id, label: Text(t.label))],
                    selected: {_terminalId},
                    onSelectionChanged: _busy ? null : (v) => _pickTerminal(v.first),
                  ),
                ],
                const SizedBox(height: 24),
                FilledButton.icon(
                  onPressed: _busy || _dir.isEmpty || (widget.resume == null && !can.any((p) => p.id == _provider)) ? null : _start,
                  icon: const Icon(Icons.play_arrow),
                  label: Text(_uploading ?? '${widget.resume != null ? 'Resume' : 'Start'} in ${_client.terminalLabel(_terminalId)}'),
                ),
                const SizedBox(height: 8),
                Text(
                  _terminalId == 'crabitty'
                      ? 'Runs on ${_client.info.displayName} in a Crabitty session you can also open in a Crabitty window there.'
                      : 'Runs on ${_client.info.displayName} inside a tmux session you can also attach to from a terminal.',
                  style: Theme.of(context).textTheme.bodySmall,
                ),
                if (widget.resume != null) Padding(padding: const EdgeInsets.only(top: 8), child: Row(children: [providerBadge(context, _client.provider(widget.resume!.provider)), const SizedBox(width: 8), Expanded(child: Text(widget.resume!.displayTitle, overflow: TextOverflow.ellipsis))])),
              ],
            ),
    );
  }
}
