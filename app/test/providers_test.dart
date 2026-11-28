import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/client.dart';
import 'package:porthole/providers.dart';
import 'package:porthole/screens/new_session.dart';
import 'package:porthole/widgets/event_tile.dart';
import 'package:porthole/widgets/session_tile.dart';
import 'package:porthole/models.dart';

import 'fakes.dart';

/// A client that also answers repos.list and session.spawn.
class _SpawnClient extends FakeClient {
  String lastProvider = '';

  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    if (type == 'repos.list') {
      requests.add((type, payload ?? const {}));
      return {
        'ok': true,
        'data': [
          {'name': 'porthole', 'path': '/work/porthole', 'source': 'repo', 'branch': 'main', 'last_provider': lastProvider},
        ],
      };
    }
    if (type == 'session.spawn') {
      requests.add((type, payload ?? const {}));
      return {'ok': true, 'data': session('${payload!['provider']}:pending:%1', pending: true)};
    }
    return super.request(type, payload);
  }
}

Map<String, dynamic> _prov(String id, {String? label, bool enabled = true, bool installed = true, Map<String, dynamic> caps = const {}}) =>
    {'id': id, 'label': ?label, 'enabled': enabled, 'installed': installed, 'caps': caps};

const _claudeCaps = {'hooks': true, 'approvals': true, 'questions': true, 'modes': ['default', 'plan', 'acceptEdits', 'auto'], 'mode_switch': true, 'queue': true, 'bang': true, 'subagents': true, 'images': true};

Future<_SpawnClient> _pumpNewSession(WidgetTester tester, Map<String, dynamic> hello, {String lastProvider = ''}) async {
  final c = _SpawnClient()..lastProvider = lastProvider;
  c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], ...hello});
  // A fresh key each time: a second screen in one test must not reuse the
  // state of the first.
  await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: NewSessionScreen(client: c)));
  await tester.pump();
  await tester.pump();
  return c;
}

void main() {
  group('provider table', () {
    test('hello.providers is taken as sent, in the daemon order', () {
      final p = providersFromHello({
        'features': {'claude': true, 'codex': true},
        'providers': [
          _prov('codex', label: 'Codex', caps: {'hooks': true}),
          _prov('claude', label: 'Claude', caps: _claudeCaps),
          _prov('copilot', label: 'Copilot', installed: false, caps: {'hooks': true, 'approvals': true, 'modes': ['standard', 'plan']}),
          _prov('aider', label: 'Aider', enabled: false),
        ],
      });
      expect(p.keys, ['codex', 'claude', 'copilot', 'aider']);
      expect(p['claude']!.caps.modeSwitch, isTrue);
      expect(p['claude']!.caps.modes, ['default', 'plan', 'acceptEdits', 'auto']);
      expect(p['claude']!.product, 'Claude Code');
      expect(p['claude']!.color, const Color(0xFFD97757));
      // What the daemon does not claim is off, even for a built-in agent.
      expect(p['codex']!.caps.hooks, isTrue);
      expect(p['codex']!.caps.approvals, isFalse);
      expect(p['codex']!.caps.modes, isEmpty);
      expect(p['copilot']!.caps.approvals, isTrue);
      expect(p['copilot']!.caps.modeSwitch, isFalse);
      expect(p['copilot']!.canStart, isFalse, reason: 'its binary was not found');
      expect(p['aider']!.known, isFalse);
      expect(p['aider']!.label, 'Aider');
      expect(p['aider']!.canStart, isFalse, reason: 'disabled in the daemon config');
    });

    test('a daemon without hello.providers has Claude and Codex, switched by features', () {
      var p = providersFromHello({'features': {'claude': true, 'codex': true, 'push': false, 'tmux': true}});
      expect(p.keys, ['claude', 'codex']);
      expect(p.values.every((x) => x.canStart), isTrue);
      expect(p['claude']!.caps.approvals, isTrue);
      expect(p['claude']!.caps.modeSwitch, isTrue);
      expect(p['codex']!.caps.approvals, isFalse);

      p = providersFromHello({'features': {'codex': false}});
      expect(p['claude']!.canStart, isTrue, reason: 'a missing switch counts as on');
      expect(p['codex']!.canStart, isFalse);

      p = providersFromHello({'name': 'old'});
      expect(p.keys, ['claude', 'codex']);
      p = providersFromHello({'providers': const []});
      expect(p.keys, ['claude', 'codex']);
    });

    test('an agent this build has never heard of keeps its own name', () {
      final p = providerFallback('aider');
      expect(p.label, 'Aider');
      expect(p.known, isFalse);
      expect(p.color, isNot(providerFallback('codex').color));
      expect(p.caps.approvals || p.caps.modeSwitch || p.caps.questions, isFalse);
      expect(providerFallback('').label, 'Agent');
      // The agents added after Claude and Codex have their own entries.
      expect(providerFallback('antigravity').label, 'Antigravity');
      expect(providerFallback('copilot').label, 'Copilot');
      expect({for (final b in builtinProviders) b.color}.length, builtinProviders.length, reason: 'one colour each');
    });

    test('malformed entries in hello.providers are skipped', () {
      final p = providersFromHello({
        'providers': [
          'claude',
          {'label': 'No id'},
          {'id': ''},
          {'id': 'codex', 'caps': {'modes': ['a', 3, null]}},
        ],
      });
      expect(p.keys, ['codex']);
      expect(p['codex']!.caps.modes, ['a']);
      expect(p['codex']!.label, 'Codex');
    });
  });

  group('filters', () {
    test('offered when there is more than one agent to choose between', () {
      final c = FakeClient();
      c.inject('hello', {'sessions': [session('claude:a')], 'providers': [_prov('claude', caps: _claudeCaps)]});
      expect(filterProviders([c]), isEmpty, reason: 'one agent: nothing to filter');
      expect(filterProviders([c], selected: 'codex').map((p) => p.id), ['claude', 'codex'], reason: 'a filter set earlier stays visible');

      final d = FakeClient();
      d.inject('hello', {
        'sessions': [
          {...session('aider:z'), 'provider': 'aider'},
          {...session('copilot:y'), 'provider': 'copilot'},
        ],
        'providers': [_prov('copilot'), _prov('codex', installed: false)],
      });
      expect(filterProviders([c, d]).map((p) => p.id), ['claude', 'copilot', 'aider'], reason: 'built-in order, unknown last; codex cannot start and has no session');
      c.close();
      d.close();
    });
  });

  group('session rows', () {
    testWidgets('the badge names the agent, never another one', (tester) async {
      Session s(String provider) => Session.fromJson({...session('$provider:1', status: 'idle'), 'provider': provider});
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: ListView(children: [
            SessionTile(s: s('claude'), onTap: () {}),
            SessionTile(s: s('codex'), onTap: () {}),
            SessionTile(s: s('antigravity'), onTap: () {}),
            SessionTile(s: s('aider'), onTap: () {}),
            SessionTile(s: s('copilot'), provider: providerFallback('copilot').copyWith(label: 'GH Copilot'), onTap: () {}),
          ]),
        ),
      ));
      expect(find.text('Claude'), findsOneWidget);
      expect(find.text('Codex'), findsOneWidget);
      expect(find.text('Antigravity'), findsOneWidget);
      expect(find.text('Aider'), findsOneWidget);
      expect(find.text('GH Copilot'), findsOneWidget, reason: "the daemon's label wins");
    });

    testWidgets('a mode tag shows for any agent that reports a mode', (tester) async {
      final s = Session.fromJson({...session('copilot:1', status: 'idle'), 'provider': 'copilot', 'permission_mode': 'plan'});
      final t = Session.fromJson({...session('codex:1', status: 'idle'), 'provider': 'codex'});
      await tester.pumpWidget(MaterialApp(home: Scaffold(body: ListView(children: [SessionTile(s: s, onTap: () {}), SessionTile(s: t, onTap: () {})]))));
      expect(find.textContaining('⏸ Plan'), findsOneWidget);
    });

    testWidgets('another agent\'s name for a mode shows as that mode', (tester) async {
      final s = Session.fromJson({...session('antigravity:1', status: 'busy'), 'provider': 'antigravity', 'permission_mode': 'accept-edits'});
      await tester.pumpWidget(MaterialApp(home: Scaffold(body: ListView(children: [SessionTile(s: s, onTap: () {})]))));
      expect(find.textContaining('⏵⏵ Edits'), findsOneWidget);
    });
  });

  group('tool cards', () {
    testWidgets('an agent\'s own tool and argument names get the summary and the icon', (tester) async {
      Event use(String name, Map<String, dynamic> input) => Event.fromJson({'seq': 1, 'type': 'tool.use', 'ts': '2026-01-01T00:00:00Z', 'tool': {'id': 't', 'name': name, 'input': input}});
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: ListView(children: [
            EventTile(event: use('run_command', {'CommandLine': 'ls -la', 'WaitMsBeforeAsync': 5000, 'toolSummary': 'List files'})),
            EventTile(event: use('read_file', {'Path': '/work/notes.txt'})),
            EventTile(event: use('edit_file', {'Path': '/work/main.go', 'Target': 'a', 'Replacement': 'b'})),
          ]),
        ),
      ));
      expect(find.text('run_command  ls -la'), findsOneWidget);
      expect(find.text('read_file  /work/notes.txt'), findsOneWidget);
      expect(find.text('edit_file  /work/main.go'), findsOneWidget);
      expect(find.byIcon(Icons.terminal), findsOneWidget);
      expect(find.byIcon(Icons.description_outlined), findsOneWidget);
      expect(find.byIcon(Icons.edit_outlined), findsOneWidget);
    });
  });

  group('session screen', () {
    testWidgets('names the agent and offers the mode switch only where the daemon says it works', (tester) async {
      final copilot = {...session('copilot:1', status: 'idle'), 'provider': 'copilot', 'permission_mode': 'plan'};
      // This hello has no provider list: the built-in entry, which claims
      // nothing for an agent older daemons never had.
      final c = await pumpSession(tester, 'copilot:1', sessions: [copilot]);
      expect(find.text('Copilot'), findsOneWidget);
      expect(find.text('Message Copilot'), findsOneWidget);
      expect(find.byKey(const ValueKey('mode-button')), findsNothing);

      c.inject('hello', {
        'sessions': [copilot],
        'providers': [_prov('copilot', label: 'Copilot', caps: {'hooks': true, 'modes': ['default', 'plan'], 'mode_switch': true})],
      });
      await tester.pump();
      expect(find.byKey(const ValueKey('mode-button')), findsOneWidget);
      expect(find.text('⏸ Plan'), findsOneWidget);
      await finish(tester, c);
    });

    testWidgets('an unknown agent gets its own name and the plain controls', (tester) async {
      final c = await pumpSession(tester, 'aider:1', sessions: [
        {...session('aider:1', status: 'idle'), 'provider': 'aider'},
      ]);
      expect(find.text('Aider'), findsOneWidget);
      expect(find.text('Message Aider'), findsOneWidget);
      expect(find.text('Codex'), findsNothing);
      expect(find.byKey(const ValueKey('mode-button')), findsNothing);
      await finish(tester, c);
    });
  });

  group('new session', () {
    testWidgets('an old daemon still offers Claude Code and Codex with the Claude modes', (tester) async {
      final c = await _pumpNewSession(tester, {'features': {'claude': true, 'codex': true}});
      expect(find.byType(SegmentedButton<String>), findsOneWidget);
      expect(find.text('Claude Code'), findsOneWidget);
      expect(find.text('Codex'), findsOneWidget);
      expect(find.text('Permission mode'), findsOneWidget);
      await tester.tap(find.text('Codex'));
      await tester.pump();
      expect(find.text('Permission mode'), findsNothing, reason: 'Codex has no modes');
      await tester.tap(find.text('Claude Code'));
      await tester.pump();
      expect(find.text('Permission mode'), findsOneWidget);
      // Starting is the last step: the screen closes itself afterwards.
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single, {'provider': 'claude', 'dir': '/work/porthole'}, reason: 'the default mode is not sent');
      c.close();
    });

    testWidgets('a disabled agent is not offered', (tester) async {
      final c = await _pumpNewSession(tester, {'features': {'claude': true, 'codex': false}});
      expect(find.text('Claude Code'), findsOneWidget);
      expect(find.text('Codex'), findsNothing);
      c.close();
    });

    testWidgets('more than two agents are chips, and the chosen mode is sent', (tester) async {
      final c = await _pumpNewSession(tester, {
        'providers': [
          _prov('claude', label: 'Claude', caps: _claudeCaps),
          _prov('codex', label: 'Codex', caps: {'hooks': true}),
          _prov('antigravity', label: 'Antigravity', caps: {'hooks': true, 'modes': ['default', 'accept-edits', 'plan', 'auto', 'turbo']}),
          _prov('copilot', label: 'Copilot', installed: false),
        ],
      });
      expect(find.byType(SegmentedButton<String>), findsNothing);
      expect(find.byType(ChoiceChip), findsNWidgets(3), reason: 'Copilot is not installed there');
      expect(find.text('Copilot'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('provider-antigravity')));
      await tester.pump();
      expect(find.text('Permission mode'), findsOneWidget);
      await tester.tap(find.text('Manual (ask before each tool)'));
      await tester.pumpAndSettle();
      // Another agent's spelling of a mode reads like the mode; one this
      // build has no label for is listed under its own name.
      expect(find.text('turbo'), findsOneWidget);
      expect(find.text('accept-edits'), findsNothing);
      await tester.tap(find.text('Accept edits').last);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single, {'provider': 'antigravity', 'dir': '/work/porthole', 'permission_mode': 'accept-edits'});
      c.close();
    });

    testWidgets('the agent last used in the repository is preselected when it can start', (tester) async {
      var c = await _pumpNewSession(tester, {'features': {'claude': true, 'codex': true}}, lastProvider: 'codex');
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single['provider'], 'codex');
      c.close();

      c = await _pumpNewSession(tester, {'features': {'claude': true, 'codex': false}}, lastProvider: 'codex');
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn').single['provider'], 'claude', reason: 'Codex is switched off there');
      c.close();
    });

    testWidgets('a machine with no agent says so and cannot start', (tester) async {
      final c = await _pumpNewSession(tester, {
        'providers': [_prov('claude', installed: false), _prov('codex', enabled: false)],
      });
      expect(find.textContaining('No agent CLI was found'), findsOneWidget);
      await tester.tap(find.text('Start in tmux'));
      await tester.pump();
      expect(c.sent('session.spawn'), isEmpty);
      c.close();
    });
  });
}
