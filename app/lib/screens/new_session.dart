import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../client.dart';
import '../models.dart';
import '../providers.dart';
import '../store.dart';

class NewSessionScreen extends StatefulWidget {
  const NewSessionScreen({super.key, required this.client, this.resume, this.allowMachinePick = false});
  final DaemonClient client;
  final Session? resume;
  /// Show a machine selector (unified home with several machines).
  final bool allowMachinePick;
  @override
  State<NewSessionScreen> createState() => _NewSessionScreenState();
}

class _NewSessionScreenState extends State<NewSessionScreen> {
  Widget _machinePicker(BuildContext context) {
    final store = context.watch<AppStore>();
    return Padding(
      padding: const EdgeInsets.only(bottom: 16),
      child: DropdownButtonFormField<String>(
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
  final _prompt = TextEditingController();
  String? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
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
        }
      });
    } catch (e) {
      if (mounted) setState(() => _error = '$e');
    }
  }

  Future<void> _start() async {
    if (_repo == null) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final s = await _client.spawn(
        provider: _provider,
        dir: _repo!.path,
        resume: widget.resume?.id,
        prompt: _prompt.text.trim(),
        permissionMode: _startMode,
      );
      if (mounted) {
        context.read<AppStore>().markUsed(_client.info);
        Navigator.of(context).pop(s);
      }
    } catch (e) {
      setState(() => _error = '$e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// The modes the chosen agent can start in; the first is its default.
  List<String> get _modes => widget.resume != null ? const [] : _client.provider(_provider).caps.modes;

  /// The mode to ask for, or null to let the agent start in its default.
  String? get _startMode {
    final modes = _modes;
    if (_mode.isEmpty || !modes.contains(_mode) || _mode == modes.first) return null;
    return _mode;
  }

  void _pick(String id) => setState(() {
        _provider = id;
        _mode = '';
      });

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
        _ => PermissionMode.byValue(mode)?.label ?? mode,
      };

  @override
  Widget build(BuildContext context) {
    final can = _client.startableProviders;
    final modes = _modes;
    return Scaffold(
      appBar: AppBar(title: Text(widget.resume != null ? 'Resume session' : 'New session')),
      body: _repos == null && _error == null
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              padding: const EdgeInsets.all(16),
              children: [
                if (widget.allowMachinePick && widget.resume == null) _machinePicker(context),
                if (_error != null) Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                if (widget.resume == null) _providerPicker(can),
                const SizedBox(height: 16),
                if (_repos != null && _repos!.isEmpty) const Text('No repositories found. Set `workspaces` in the daemon config.'),
                DropdownButtonFormField<Repo>(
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
                    key: ValueKey('mode-$_provider'),
                    initialValue: modes.contains(_mode) ? _mode : modes.first,
                    decoration: const InputDecoration(labelText: 'Permission mode'),
                    items: [for (final m in modes) DropdownMenuItem(value: m, child: Text(_modeLabel(m)))],
                    onChanged: (v) => setState(() => _mode = v ?? ''),
                  ),
                const SizedBox(height: 16),
                TextField(controller: _prompt, minLines: 2, maxLines: 6, decoration: const InputDecoration(labelText: 'First prompt (optional)', border: OutlineInputBorder())),
                const SizedBox(height: 24),
                FilledButton.icon(
                  onPressed: _busy || _repo == null || (widget.resume == null && !can.any((p) => p.id == _provider)) ? null : _start,
                  icon: const Icon(Icons.play_arrow),
                  label: Text(widget.resume != null ? 'Resume in tmux' : 'Start in tmux'),
                ),
                const SizedBox(height: 8),
                Text('Runs on ${_client.info.displayName} inside a tmux session you can also attach to from a terminal.', style: Theme.of(context).textTheme.bodySmall),
                if (widget.resume != null) Padding(padding: const EdgeInsets.only(top: 8), child: Row(children: [providerBadge(context, _client.provider(widget.resume!.provider)), const SizedBox(width: 8), Expanded(child: Text(widget.resume!.displayTitle, overflow: TextOverflow.ellipsis))])),
              ],
            ),
    );
  }
}
