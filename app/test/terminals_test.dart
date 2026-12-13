import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/client.dart' show ConnState;
import 'package:porthole/models.dart';
import 'package:porthole/screens/new_session.dart';
import 'package:porthole/screens/terminals.dart';
import 'package:porthole/widgets/close_dialog.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fakes.dart';

const _both = [
  {'id': 'crabitty', 'label': 'Crabitty', 'available': true, 'default': true},
  {'id': 'tmux', 'label': 'tmux', 'available': true},
];

Map<String, dynamic> _pane(String id, {String kind = '', String sessionKey = '', String runId = '', String program = 'zsh', bool dead = false}) =>
    {'pane_id': id, 'token': 'tok-$id', 'pid': dead ? 0 : 100, 'program': program, 'cwd': '/home/u/work/porthole', 'dead': dead, 'kind': kind, 'session_key': sessionKey, 'run_id': runId};

/// The agent claude:a in a Crabitty session of two tabs: its own tab is
/// split with a shell, the second tab holds a run. A tmux session with one
/// plain pane, and the daemon's own usage read.
List<Map<String, dynamic>> _fixture() => [
      {
        'terminal': 'crabitty',
        'name': 'default-1',
        'id': r'$3',
        'attached': 1,
        'tabs': [
          {
            'id': '@2',
            'index': 1,
            'panes': [_pane('c%1', kind: 'agent', sessionKey: 'claude:a', program: 'claude'), _pane('c%4')],
          },
          {
            'id': '@7',
            'name': 'ph-run-abc',
            'index': 2,
            'panes': [_pane('c%8', kind: 'run', sessionKey: 'claude:a', runId: 'abc', program: 'sh')],
          },
        ],
      },
      {
        'terminal': 'tmux',
        'name': 'ph-claude-0123abcd',
        'id': r'$0',
        'started_here': true,
        'tabs': [
          {
            'id': '@0',
            'index': 0,
            'panes': [_pane('%9', dead: true, program: 'claude')],
          },
        ],
      },
      {
        'terminal': 'tmux',
        'name': 'ph-usage-antigravity',
        'id': r'$1',
        'tabs': [
          {
            'id': '@1',
            'index': 0,
            'panes': [_pane('%10', kind: 'usage', program: 'agy')],
          },
        ],
      },
    ];

/// A client that lists terminals and can refuse a close.
class _TermClient extends FakeClient {
  List<Map<String, dynamic>> list = _fixture();
  String? refuseClose;
  bool failList = false;

  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    switch (type) {
      case 'terminal.list':
        requests.add((type, payload ?? const {}));
        await null;
        if (failList) throw StateError('no terminal answers');
        return {'ok': true, 'data': {'sessions': list}};
      case 'terminal.close' || 'session.close':
        requests.add((type, payload ?? const {}));
        await null;
        if (refuseClose != null) throw StateError(refuseClose!);
        return {'ok': true};
      case 'repos.list':
        requests.add((type, payload ?? const {}));
        return {
          'ok': true,
          'data': [
            {'name': 'porthole', 'path': '/work/porthole', 'source': 'repo', 'branch': 'main', 'last_provider': ''},
          ],
        };
      case 'session.spawn':
        requests.add((type, payload ?? const {}));
        return {'ok': true, 'data': session('${payload!['provider']}:pending:c%1', pending: true)};
    }
    return super.request(type, payload);
  }
}

Map<String, dynamic> _agent(String key, {String pane = 'c%1', String terminal = 'crabitty', String name = 'default-1'}) => {...session(key, pane: pane, tmux: name, title: 'Fix the relay'), 'terminal': terminal};

const _on = {'close': true, 'terminals': true, 'tmux': true, 'claude': true};

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('models', () {
    test('a terminal list is read with its tabs and panes, and bad entries skipped', () {
      final s = TermSession.fromJson({
        ..._fixture().first,
        'tabs': [..._fixture().first['tabs'] as List, 'junk', {'id': '@9', 'index': 3, 'panes': [7, _pane('c%9')]}],
      });
      expect(s.terminal, 'crabitty');
      expect(s.tabs.length, 3);
      expect(s.paneCount, 4);
      expect(s.tabs.first.panes.first.kind, 'agent');
      expect(s.tabs.first.panes.first.token, 'tok-c%1');
      expect(s.closable, isTrue);
      expect(TermSession.fromJson(_fixture()[2]).closable, isFalse, reason: 'the usage read cannot be closed');
    });

    test('close counts say what each scope takes besides the agent itself', () {
      final s = TermSession.fromJson(_fixture().first);
      final c = CloseCounts.of(s, 'c%1')!;
      expect((c.panesInTab, c.panesInSession, c.tabsInSession), (2, 3, 2));
      expect((c.agentsInTab, c.agentsInSession), (0, 0));
      expect(CloseCounts.of(s, '%404'), isNull);
      expect(closeTakes(3, 0), '3 panes');
      expect(closeTakes(1, 2), '1 pane, and ends 2 other agents');
    });

    test('hello.terminals gives the default, the labels and the wording', () {
      final c = FakeClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const []});
      expect(c.terminals, isEmpty);
      expect(c.defaultTerminal, '');
      expect(c.terminalLabel(c.defaultTerminal), 'tmux');
      expect(c.controlTerminals, 'tmux');
      expect(c.canClose || c.hasTerminals, isFalse);

      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'features': _on, 'terminals': [..._both, 'junk', {'id': ''}]});
      expect([for (final t in c.terminals) t.id], ['crabitty', 'tmux']);
      expect(c.defaultTerminal, 'crabitty');
      expect(c.terminalLabel('crabitty'), 'Crabitty');
      expect(c.controlTerminals, 'tmux or Crabitty');
      expect(c.canClose && c.hasTerminals, isTrue);

      // Crabitty installed but not usable: sessions start in tmux.
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'terminals': [
        {'id': 'crabitty', 'label': 'Crabitty', 'available': false},
        {'id': 'tmux', 'label': 'tmux', 'available': true, 'default': true},
      ]});
      expect(c.defaultTerminal, 'tmux');
      expect([for (final t in c.startableTerminals) t.id], ['tmux']);
      c.close();
    });

    test('a session carries its terminal', () {
      expect(Session.fromJson(_agent('claude:a')).terminal, 'crabitty');
      expect(Session.fromJson(session('claude:b')).terminal, '');
      expect(terminalTabWord('crabitty'), 'tab');
      expect(terminalTabWord('tmux'), 'window');
      expect(terminalTabWord(''), 'window');
    });
  });

  group('closing a session', () {
    Future<_TermClient> open(WidgetTester tester, {Map<String, dynamic> features = _on, _TermClient? client}) async {
      final c = client ?? _TermClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [_agent('claude:a')], 'features': features, 'terminals': _both});
      await tester.pumpWidget(MaterialApp(home: buildSession(c, 'claude:a')));
      await tester.pump();
      await tester.pump();
      return c;
    }

    // The session screen always animates (the busy ring), so it never
    // settles: menus, dialogs and snack bars are given their time instead.
    Future<void> settle(WidgetTester tester) async {
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pump(const Duration(milliseconds: 400));
    }

    Future<void> menu(WidgetTester tester) async {
      await tester.tap(find.byType(PopupMenuButton<String>));
      await settle(tester);
    }

    testWidgets('a daemon that cannot close offers no Close', (tester) async {
      final c = await open(tester, features: {'tmux': true, 'claude': true});
      await menu(tester);
      expect(find.text('Close…'), findsNothing);
      await tester.tapAt(const Offset(5, 5));
      await settle(tester);
      await finish(tester, c);
    });

    testWidgets('Close asks what to close, says what each choice takes, and sends the scope', (tester) async {
      final c = await open(tester);
      await menu(tester);
      await tester.tap(find.text('Close…'));
      await settle(tester);
      expect(c.sent('terminal.list'), hasLength(1));
      // Crabitty calls it a tab; the pane is one of two in its tab, of three
      // in the session.
      expect(find.text('Its pane'), findsOneWidget);
      expect(find.text('Its tab'), findsOneWidget);
      expect(find.text('Closes 2 panes.'), findsOneWidget);
      expect(find.text('The whole session'), findsOneWidget);
      expect(find.text('Closes 3 panes in 2 tabs.'), findsOneWidget);
      expect(c.sent('session.close'), isEmpty, reason: 'nothing closes before it is confirmed');
      await tester.tap(find.byKey(const ValueKey('close-tab')));
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await settle(tester);
      expect(c.sent('session.close').single, {'key': 'claude:a', 'scope': 'tab'});
      expect(find.text('Closed'), findsOneWidget);
      await finish(tester, c);
    });

    testWidgets('Cancel closes nothing, and the pane is the default choice', (tester) async {
      final c = await open(tester);
      await menu(tester);
      await tester.tap(find.text('Close…'));
      await settle(tester);
      await tester.tap(find.text('Cancel'));
      await settle(tester);
      expect(c.sent('session.close'), isEmpty);
      await menu(tester);
      await tester.tap(find.text('Close…'));
      await settle(tester);
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await settle(tester);
      expect(c.sent('session.close').single['scope'], 'pane');
      await finish(tester, c);
    });

    testWidgets('a session alone in its terminal session is asked about once, without choices', (tester) async {
      final c = _TermClient()
        ..list = [
          {
            'terminal': 'crabitty',
            'name': 'default-1',
            'id': r'$3',
            'tabs': [
              {'id': '@2', 'index': 1, 'panes': [_pane('c%1', kind: 'agent', sessionKey: 'claude:a')]},
            ],
          },
        ];
      await open(tester, client: c);
      await menu(tester);
      await tester.tap(find.text('Close…'));
      await settle(tester);
      expect(find.text('Close this session?'), findsOneWidget);
      expect(find.text('Its tab'), findsNothing);
      expect(find.textContaining('closes its Crabitty session “default-1”'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await settle(tester);
      expect(c.sent('session.close').single, {'key': 'claude:a', 'scope': 'pane'});
      await finish(tester, c);
    });

    testWidgets('a refusal is shown, and without a terminal list the choices have no numbers', (tester) async {
      final c = _TermClient()
        ..failList = true
        ..refuseClose = 'the terminal changed since it was listed; refresh and try again';
      await open(tester, client: c);
      await menu(tester);
      await tester.tap(find.text('Close…'));
      await settle(tester);
      expect(find.text('Closes every pane in the tab.'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('close-session')));
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await settle(tester);
      expect(c.sent('session.close').single['scope'], 'session');
      expect(find.textContaining('Could not close: the terminal changed'), findsOneWidget);
      await finish(tester, c);
    });

    testWidgets('a read-only session says which terminals would make it controllable', (tester) async {
      final c = _TermClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [{..._agent('claude:a'), 'controllable': false, 'pane_id': null, 'terminal': ''}], 'features': _on, 'terminals': _both});
      await tester.pumpWidget(MaterialApp(home: buildSession(c, 'claude:a')));
      await tester.pump();
      await tester.pump();
      expect(find.textContaining('not running inside tmux or a Crabitty window'), findsOneWidget);
      expect(find.text('Read-only: not running in tmux or Crabitty'), findsOneWidget);
      await menu(tester);
      expect(find.text('Close…'), findsNothing, reason: 'nothing of a read-only session can be closed from here');
      await tester.tapAt(const Offset(5, 5));
      await settle(tester);
      await finish(tester, c);
    });
  });

  group('terminals screen', () {
    Future<_TermClient> open(WidgetTester tester, {_TermClient? client}) async {
      final c = client ?? _TermClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [_agent('claude:a')], 'features': _on, 'terminals': _both});
      await tester.pumpWidget(MaterialApp(home: TerminalsScreen(client: c)));
      await tester.pumpAndSettle();
      return c;
    }

    testWidgets('lists every session with what runs in each pane', (tester) async {
      final c = await open(tester);
      expect(find.text('default-1'), findsOneWidget);
      expect(find.text('Crabitty · 2 tabs · open at the machine'), findsOneWidget);
      expect(find.text('ph-claude-0123abcd'), findsOneWidget);
      expect(find.text('tmux · 1 window · started by Porthole'), findsOneWidget);
      // The agent by its session's title, the run and the plain shell.
      expect(find.text('Claude · Fix the relay'), findsOneWidget);
      expect(find.text('Command started from the app'), findsOneWidget);
      expect(find.text('zsh'), findsOneWidget);
      expect(find.textContaining('ended'), findsOneWidget);
      // The daemon's own usage read is shown but cannot be closed.
      expect(find.text("Porthole reading an account's usage"), findsOneWidget);
      expect(find.byKey(const ValueKey('close-pane-%10')), findsNothing);
      expect(find.byKey(const ValueKey(r'close-session-tmux-$1')), findsNothing);
      await finish(tester, c);
    });

    testWidgets('closing a pane sends the pane with its token and reads the list again', (tester) async {
      final c = await open(tester);
      await tester.tap(find.byKey(const ValueKey('close-pane-c%4')));
      await tester.pumpAndSettle();
      expect(find.text('Close this pane?'), findsOneWidget);
      expect(find.text('Ends zsh and closes its pane.'), findsOneWidget);
      expect(c.sent('terminal.close'), isEmpty);
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await tester.pumpAndSettle();
      expect(c.sent('terminal.close').single, {'pane_id': 'c%4', 'token': 'tok-c%4', 'scope': 'pane'});
      expect(c.sent('terminal.list'), hasLength(2));
      await finish(tester, c);
    });

    testWidgets('a tab and a session close at their own scope, and say what goes', (tester) async {
      final c = await open(tester);
      await tester.tap(find.byKey(const ValueKey('close-tab-crabitty-@2')));
      await tester.pumpAndSettle();
      expect(find.text('Close this tab?'), findsOneWidget);
      expect(find.text('Closes 2 panes. What runs there ends.'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await tester.pumpAndSettle();
      expect(c.sent('terminal.close').last, {'pane_id': 'c%1', 'token': 'tok-c%1', 'scope': 'tab'});

      await tester.tap(find.byKey(const ValueKey(r'close-session-crabitty-$3')));
      await tester.pumpAndSettle();
      expect(find.text('Close session “default-1”?'), findsOneWidget);
      expect(find.text('Closes 3 panes in 2 tabs, and ends 1 agent. What runs there ends.'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(c.sent('terminal.close'), hasLength(1), reason: 'Cancel closes nothing');
      await finish(tester, c);
    });

    testWidgets('a refused close shows the reason and refreshes', (tester) async {
      final c = await open(tester);
      c.refuseClose = 'the terminal changed since it was listed; refresh and try again';
      await tester.tap(find.byKey(const ValueKey('close-pane-%9')));
      await tester.pumpAndSettle();
      expect(find.text('Its program has already ended. Closes the pane.'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('close-confirm')));
      await tester.pumpAndSettle();
      expect(find.textContaining('the terminal changed since it was listed'), findsOneWidget);
      expect(c.sent('terminal.list'), hasLength(2));
      await finish(tester, c);
    });

    testWidgets('no sessions, and a list that cannot be read', (tester) async {
      final c = await open(tester, client: _TermClient()..list = []);
      expect(find.textContaining('No terminal sessions on desk'), findsOneWidget);
      expect(find.textContaining('Sessions of tmux or Crabitty show here'), findsOneWidget);
      await finish(tester, c);

      final d = await open(tester, client: _TermClient()..failList = true);
      expect(find.text('no terminal answers'), findsOneWidget);
      await finish(tester, d);
    });

    testWidgets('the list is read again when the machine comes back', (tester) async {
      final c = await open(tester, client: _TermClient()..failList = true);
      expect(find.text('no terminal answers'), findsOneWidget);
      c.failList = false;
      c.setState(ConnState.disconnected);
      await tester.pump();
      expect(c.sent('terminal.list'), hasLength(1));
      c.setState(ConnState.connected);
      await tester.pumpAndSettle();
      expect(c.sent('terminal.list'), hasLength(2));
      expect(find.text('no terminal answers'), findsNothing);
      await finish(tester, c);
    });
  });

  group('starting in a terminal', () {
    Future<_TermClient> open(WidgetTester tester, List<Map<String, dynamic>> terminals) async {
      final c = _TermClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'features': _on, 'terminals': terminals});
      await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: NewSessionScreen(client: c)));
      await tester.pump();
      await tester.pump();
      await tester.pump();
      return c;
    }

    testWidgets('with both terminals the default is chosen and the other can be picked', (tester) async {
      final c = await open(tester, _both);
      expect(find.byKey(const ValueKey('new-terminal')), findsOneWidget);
      await tester.ensureVisible(find.text('Start in Crabitty'));
      expect(find.textContaining('in a Crabitty session you can also open in a Crabitty window'), findsOneWidget);
      await tester.tap(find.descendant(of: find.byKey(const ValueKey('new-terminal')), matching: find.text('tmux')));
      await tester.pump();
      await tester.pump();
      await tester.ensureVisible(find.text('Start in tmux'));
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single['terminal'], 'tmux');
      // The choice is remembered for the machine.
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getString('new_session.terminal.m'), 'tmux');
      c.close();
    });

    testWidgets('with one terminal there is nothing to pick, and it is named', (tester) async {
      final c = await open(tester, [
        {'id': 'crabitty', 'label': 'Crabitty', 'available': false},
        {'id': 'tmux', 'label': 'tmux', 'available': true, 'default': true},
      ]);
      expect(find.byKey(const ValueKey('new-terminal')), findsNothing);
      await tester.ensureVisible(find.text('Start in tmux'));
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single['terminal'], 'tmux');
      c.close();
    });

    testWidgets('a remembered terminal the machine no longer has gives way to its default', (tester) async {
      SharedPreferences.setMockInitialValues({'new_session.terminal.m': 'crabitty'});
      final c = await open(tester, [
        {'id': 'tmux', 'label': 'tmux', 'available': true, 'default': true},
      ]);
      await tester.ensureVisible(find.text('Start in tmux'));
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single['terminal'], 'tmux');
      c.close();
    });
  });
}
