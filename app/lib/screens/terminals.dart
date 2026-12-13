import 'package:flutter/material.dart';

import '../client.dart';
import '../models.dart';
import '../widgets/close_dialog.dart';
import 'session.dart';

/// Every terminal session on a machine, in each terminal the daemon drives,
/// with its tabs and panes: the ones an agent runs in and the ones nothing
/// of Porthole's runs in. Each pane, tab and session can be closed from
/// here, which is otherwise done at the machine.
class TerminalsScreen extends StatefulWidget {
  const TerminalsScreen({super.key, required this.client});
  final DaemonClient client;

  @override
  State<TerminalsScreen> createState() => _TerminalsScreenState();
}

class _TerminalsScreenState extends State<TerminalsScreen> {
  List<TermSession>? _sessions;
  String? _error;
  bool _loading = false;
  bool _wasOnline = false;

  @override
  void initState() {
    super.initState();
    _wasOnline = widget.client.online;
    widget.client.addListener(_onClient);
    _load();
  }

  @override
  void dispose() {
    widget.client.removeListener(_onClient);
    super.dispose();
  }

  /// Reads the list again when the machine is back after a dropped
  /// connection: what is shown may be out of date, or never arrived.
  void _onClient() {
    final online = widget.client.online;
    final back = online && !_wasOnline;
    _wasOnline = online;
    if (back && mounted) _load();
  }

  Future<void> _load() async {
    if (_loading) return;
    setState(() => _loading = true);
    try {
      final list = await widget.client.listTerminals();
      if (!mounted) return;
      setState(() {
        _sessions = list;
        _error = null;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = _message(e));
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  static String _message(Object e) => e is StateError ? e.message : '$e';

  Future<void> _close(TermPane pane, CloseScope scope, {required String title, required String body}) async {
    final messenger = ScaffoldMessenger.of(context);
    if (!await confirmClose(context, title: title, body: body)) return;
    try {
      await widget.client.closeTerminal(pane, scope);
    } catch (e) {
      messenger.showSnackBar(SnackBar(content: Text(_message(e))));
    }
    // Either way the list is no longer what was shown.
    await _load();
  }

  String _what(TermPane p) {
    if (p.kind == 'agent') {
      final s = widget.client.sessions[p.sessionKey];
      final who = s == null ? 'an agent' : widget.client.provider(s.provider).label;
      return 'Ends $who and closes its pane. The conversation stays in the history and can be resumed.';
    }
    if (p.kind == 'run') return 'Ends the command running there and closes its pane.';
    if (p.dead) return 'Its program has already ended. Closes the pane.';
    return p.program.isEmpty ? 'Ends what runs there and closes the pane.' : 'Ends ${p.program} and closes its pane.';
  }

  @override
  Widget build(BuildContext context) {
    final client = widget.client;
    final sessions = _sessions;
    return Scaffold(
      appBar: AppBar(
        title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('Terminals'),
          Text(client.info.displayName, style: TextStyle(fontSize: 11, color: Theme.of(context).colorScheme.onSurfaceVariant)),
        ]),
        actions: [
          IconButton(tooltip: 'Refresh', icon: const Icon(Icons.refresh), onPressed: _loading ? null : _load),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: _load,
        child: sessions == null
            ? ListView(children: [
                if (_error != null)
                  Padding(padding: const EdgeInsets.all(24), child: Text(_error!, textAlign: TextAlign.center))
                else
                  const Padding(padding: EdgeInsets.all(48), child: Center(child: CircularProgressIndicator())),
              ])
            : ListView(
                padding: const EdgeInsets.only(bottom: 24),
                children: [
                  if (_error != null) MaterialBanner(content: Text(_error!), actions: [TextButton(onPressed: _load, child: const Text('Retry'))]),
                  if (sessions.isEmpty)
                    Padding(
                      padding: const EdgeInsets.all(32),
                      child: Text('No terminal sessions on ${client.info.displayName}.\n\nSessions of ${client.controlTerminals} show here, with or without an agent in them.', textAlign: TextAlign.center),
                    ),
                  for (final s in sessions) _sessionCard(context, s),
                ],
              ),
      ),
    );
  }

  Widget _sessionCard(BuildContext context, TermSession s) {
    final cs = Theme.of(context).colorScheme;
    final small = Theme.of(context).textTheme.labelSmall?.copyWith(color: cs.onSurfaceVariant);
    final tabWord = terminalTabWord(s.terminal);
    final first = s.panes.firstOrNull;
    final agents = s.panes.where((p) => p.kind == 'agent').length;
    return Card(
      key: ValueKey('term-${s.terminal}-${s.id}'),
      margin: const EdgeInsets.fromLTRB(12, 12, 12, 0),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        ListTile(
          dense: true,
          title: Text(s.name.isEmpty ? s.id : s.name, style: const TextStyle(fontWeight: FontWeight.w600)),
          subtitle: Text(
            [
              widget.client.terminalLabel(s.terminal),
              '${s.tabs.length} $tabWord${s.tabs.length == 1 ? '' : 's'}',
              if (s.attached > 0) 'open at the machine',
              if (s.startedHere) 'started by Porthole',
            ].join(' · '),
            style: small,
          ),
          trailing: first == null || !s.closable
              ? null
              : IconButton(
                  key: ValueKey('close-session-${s.terminal}-${s.id}'),
                  tooltip: 'Close session',
                  icon: const Icon(Icons.close),
                  onPressed: () => _close(first, CloseScope.session,
                      title: 'Close session “${s.name}”?',
                      body: 'Closes ${closeTakes(s.paneCount, 0)} in ${s.tabs.length} $tabWord${s.tabs.length == 1 ? '' : 's'}${agents > 0 ? ', and ends $agents agent${agents == 1 ? '' : 's'}' : ''}. What runs there ends.'),
                ),
        ),
        for (final t in s.tabs) ...[
          if (s.tabs.length > 1 || t.panes.length > 1)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 4, 0),
              child: Row(children: [
                Expanded(child: Text('${tabWord[0].toUpperCase()}${tabWord.substring(1)} ${t.index}${t.name.isEmpty ? '' : ' · ${t.name}'}', style: small, maxLines: 1, overflow: TextOverflow.ellipsis)),
                if (t.closable && t.panes.length > 1)
                  TextButton(
                    key: ValueKey('close-tab-${s.terminal}-${t.id}'),
                    onPressed: () => _close(t.panes.first, CloseScope.tab, title: 'Close this $tabWord?', body: 'Closes ${closeTakes(t.panes.length, 0)}. What runs there ends.'),
                    child: Text('Close $tabWord'),
                  ),
              ]),
            ),
          for (final p in t.panes) _paneTile(context, s, p),
        ],
        const SizedBox(height: 4),
      ]),
    );
  }

  Widget _paneTile(BuildContext context, TermSession s, TermPane p) {
    final cs = Theme.of(context).colorScheme;
    final sess = p.sessionKey.isEmpty ? null : widget.client.sessions[p.sessionKey];
    final (IconData icon, String title) = switch (p.kind) {
      'agent' => (Icons.smart_toy_outlined, sess == null ? 'Agent' : '${widget.client.provider(sess.provider).label} · ${sess.displayTitle}'),
      'run' => (Icons.play_circle_outline, 'Command started from the app'),
      'usage' => (Icons.data_usage, 'Porthole reading an account\'s usage'),
      _ => (Icons.terminal, p.program.isEmpty ? 'Pane' : p.program),
    };
    final detail = [
      if (p.dead) 'ended',
      if (p.kind != '' && p.kind != 'usage' && p.program.isNotEmpty && p.kind != 'agent') p.program,
      if (p.cwd.isNotEmpty) _shortPath(p.cwd),
    ].join(' · ');
    return ListTile(
      key: ValueKey('pane-${p.paneId}'),
      dense: true,
      leading: Icon(icon, size: 20, color: p.dead ? cs.outline : cs.onSurfaceVariant),
      title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis, style: TextStyle(color: p.dead ? cs.onSurfaceVariant : null)),
      subtitle: detail.isEmpty ? null : Text(detail, maxLines: 1, overflow: TextOverflow.ellipsis),
      onTap: sess == null ? null : () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(client: widget.client, sessionKey: sess.key))),
      trailing: !p.closable
          ? null
          : IconButton(
              key: ValueKey('close-pane-${p.paneId}'),
              tooltip: 'Close pane',
              icon: const Icon(Icons.close, size: 20),
              onPressed: () => _close(p, CloseScope.pane, title: 'Close this pane?', body: _what(p)),
            ),
    );
  }

  /// The last two parts of a path, which is what tells folders apart.
  static String _shortPath(String path) {
    final parts = path.split('/').where((x) => x.isNotEmpty).toList();
    if (parts.length <= 2) return path;
    return '…/${parts[parts.length - 2]}/${parts.last}';
  }
}
