/// Dialogs for closing a pane, a tab or a whole terminal session from the
/// phone. What runs in what closes ends, so each one says what goes before
/// it is confirmed.
library;

import 'package:flutter/material.dart';

import '../models.dart';

/// What a close at each scope takes, counted from a terminal list.
class CloseCounts {
  const CloseCounts({required this.panesInTab, required this.panesInSession, required this.tabsInSession, required this.agentsInTab, required this.agentsInSession});

  /// Counts for the pane [paneId] of [session], or null when it is not there.
  static CloseCounts? of(TermSession session, String paneId) {
    final tab = session.tabs.where((t) => t.panes.any((p) => p.paneId == paneId)).firstOrNull;
    if (tab == null) return null;
    int agents(Iterable<TermPane> ps) => ps.where((p) => p.kind == 'agent' && p.paneId != paneId).length;
    return CloseCounts(
      panesInTab: tab.panes.length,
      panesInSession: session.paneCount,
      tabsInSession: session.tabs.length,
      agentsInTab: agents(tab.panes),
      agentsInSession: agents(session.panes),
    );
  }

  final int panesInTab, panesInSession, tabsInSession;

  /// Other agents, besides the one being closed, in the tab and session.
  final int agentsInTab, agentsInSession;
}

String _n(int n, String one) => n == 1 ? '1 $one' : '$n ${one}s';

/// "3 panes" and, when other agents run there, " and ends 1 other agent".
String closeTakes(int panes, int otherAgents) => '${_n(panes, 'pane')}${otherAgents > 0 ? ', and ends ${_n(otherAgents, 'other agent')}' : ''}';

/// Asks how much of an agent's terminal to close: its pane, the tab that
/// holds it or the whole session. [counts] says what each takes; without
/// it (an older daemon, or the list could not be read) the three are
/// offered without numbers. Returns null when cancelled.
Future<CloseScope?> askCloseScope(BuildContext context, {required String terminal, required String agent, String sessionName = '', CloseCounts? counts}) {
  return showDialog<CloseScope>(
    context: context,
    builder: (_) => _CloseScopeDialog(terminal: terminal, agent: agent, sessionName: sessionName, counts: counts),
  );
}

class _CloseScopeDialog extends StatefulWidget {
  const _CloseScopeDialog({required this.terminal, required this.agent, required this.sessionName, required this.counts});
  final String terminal, agent, sessionName;
  final CloseCounts? counts;

  @override
  State<_CloseScopeDialog> createState() => _CloseScopeDialogState();
}

class _CloseScopeDialogState extends State<_CloseScopeDialog> {
  CloseScope _scope = CloseScope.pane;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final c = widget.counts;
    final tabWord = terminalTabWord(widget.terminal);
    final name = widget.sessionName.isEmpty ? '' : ' “${widget.sessionName}”';
    // With one pane in the session the three scopes are the same thing.
    final alone = c != null && c.panesInSession <= 1;
    final options = <(CloseScope, String, String)>[
      (CloseScope.pane, 'Its pane', 'Ends ${widget.agent} and closes the pane it runs in.'),
      if (c == null || c.panesInTab > 1) (CloseScope.tab, 'Its $tabWord', c == null ? 'Closes every pane in the $tabWord.' : 'Closes ${closeTakes(c.panesInTab, c.agentsInTab)}.'),
      if (c == null || c.panesInSession > c.panesInTab)
        (CloseScope.session, 'The whole session', c == null ? 'Closes every $tabWord and pane of the session$name.' : 'Closes ${closeTakes(c.panesInSession, c.agentsInSession)} in ${_n(c.tabsInSession, tabWord)}.'),
    ];
    return AlertDialog(
      title: Text(alone ? 'Close this session?' : 'Close'),
      content: SingleChildScrollView(
        child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
          if (alone)
            Text('Ends ${widget.agent} and closes its ${terminalName(widget.terminal)} session$name. The conversation stays in the history and can be resumed.')
          else ...[
            RadioGroup<CloseScope>(
              groupValue: _scope,
              onChanged: (v) => setState(() => _scope = v ?? CloseScope.pane),
              child: Column(mainAxisSize: MainAxisSize.min, children: [
                for (final (scope, title, body) in options)
                  RadioListTile<CloseScope>(key: ValueKey('close-${scope.wire}'), value: scope, contentPadding: EdgeInsets.zero, title: Text(title), subtitle: Text(body)),
              ]),
            ),
            const SizedBox(height: 8),
            Text('What runs there ends. The conversation stays in the history and can be resumed.', style: Theme.of(context).textTheme.bodySmall?.copyWith(color: cs.onSurfaceVariant)),
          ],
        ]),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: const Text('Cancel')),
        FilledButton(
          key: const ValueKey('close-confirm'),
          style: FilledButton.styleFrom(backgroundColor: cs.error, foregroundColor: cs.onError),
          onPressed: () => Navigator.of(context).pop(_scope),
          child: const Text('Close'),
        ),
      ],
    );
  }
}

/// Confirms one close whose scope is already chosen. Returns true to go on.
Future<bool> confirmClose(BuildContext context, {required String title, required String body}) async {
  final cs = Theme.of(context).colorScheme;
  final ok = await showDialog<bool>(
    context: context,
    builder: (context) => AlertDialog(
      title: Text(title),
      content: Text(body),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(false), child: const Text('Cancel')),
        FilledButton(
          key: const ValueKey('close-confirm'),
          style: FilledButton.styleFrom(backgroundColor: cs.error, foregroundColor: cs.onError),
          onPressed: () => Navigator.of(context).pop(true),
          child: const Text('Close'),
        ),
      ],
    ),
  );
  return ok == true;
}
