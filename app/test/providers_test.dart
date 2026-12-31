import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/client.dart';
import 'package:porthole/providers.dart';
import 'package:porthole/screens/new_session.dart';
import 'package:porthole/widgets/event_tile.dart';
import 'package:porthole/widgets/session_tile.dart';
import 'package:porthole/models.dart';
import 'package:shared_preferences/shared_preferences.dart';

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
    test('models and efforts are read from hello, and bad entries skipped', () {
      final p = providersFromHello({
        'providers': [
          {
            ..._prov('codex', caps: {'efforts': ['low', '', 7, 'high']}),
            'models': [
              {'id': 'gpt-a', 'label': 'GPT A', 'efforts': ['ultra']},
              {'id': ''},
              'gpt-b',
              {'id': 'gpt-c'},
            ],
          },
          _prov('claude'),
        ],
      });
      expect(p['codex']!.caps.efforts, ['low', 'high']);
      expect([for (final m in p['codex']!.models) '${m.id}|${m.display}|${m.efforts.join(',')}'], ['gpt-a|GPT A|ultra', 'gpt-c|gpt-c|']);
      expect(p['claude']!.models, isEmpty);
      expect(p['claude']!.caps.efforts, isEmpty);
    });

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

  group('prompts read off the terminal', () {
    PermissionRequest req(Map<String, dynamic> extra) => PermissionRequest.fromJson({'id': 'screen:antigravity:1:abc', 'session_key': 'antigravity:1', 'recovered': true, ...extra});

    testWidgets('a yes-or-no prompt keeps Allow and Deny on the banner', (tester) async {
      final c = FakeClient();
      final r = req({'tool_name': 'Command', 'detail': 'touch a.txt', 'prompt': 'Run this command?', 'options': ['Yes, run command', 'No, cancel']});
      await tester.pumpWidget(MaterialApp(home: Scaffold(body: PermissionBanner(client: c, req: r))));
      expect(find.textContaining('wants to run Command: touch a.txt'), findsOneWidget);
      await tester.tap(find.text('Allow'));
      await tester.pump();
      expect(c.sent('permission.answer').single, {'id': r.id, 'behavior': 'allow'});
      c.close();
    });

    testWidgets('a question with its own choices can only be skipped from the banner', (tester) async {
      final c = FakeClient();
      final r = req({'tool_name': 'Question', 'prompt': 'Question 1/1: Which colour do you prefer?', 'options': ['Red', 'Green', 'Blue', 'Write-in...']});
      await tester.pumpWidget(MaterialApp(home: Scaffold(body: PermissionBanner(client: c, req: r))));
      expect(find.textContaining('asks: Question 1/1: Which colour do you prefer?'), findsOneWidget);
      expect(find.text('Allow'), findsNothing);
      expect(find.text('Deny'), findsNothing);
      await tester.tap(find.text('Skip'));
      await tester.pump();
      expect(c.sent('permission.answer').single, {'id': r.id, 'behavior': 'deny'});
      c.close();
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

    testWidgets('the mode sheet of another agent lists its own modes and sends its spelling', (tester) async {
      final agy = {...session('antigravity:1', status: 'idle'), 'provider': 'antigravity', 'permission_mode': 'default'};
      final c = await pumpSession(tester, 'antigravity:1', sessions: [agy]);
      c.inject('hello', {
        'sessions': [agy],
        'providers': [_prov('antigravity', label: 'Antigravity', caps: {'hooks': true, 'approvals': true, 'modes': ['default', 'accept-edits', 'plan', 'auto'], 'mode_switch': true})],
      });
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('mode-button')));
      await tester.pumpAndSettle();
      // Four modes, described for an agent in general: nothing about Claude,
      // and none of the modes only Claude Code has.
      expect(find.text('⏵⏵ Accept edits'), findsOneWidget);
      expect(find.text('File edits go ahead without asking; commands still prompt.'), findsOneWidget);
      expect(find.textContaining('Claude'), findsNothing);
      expect(find.textContaining('Bypass'), findsNothing);
      await tester.tap(find.text('⏵⏵ Accept edits'));
      await tester.pumpAndSettle();
      expect(c.sent('session.mode').single, {'key': 'antigravity:1', 'mode': 'accept-edits'});
      await finish(tester, c);
    });

    testWidgets('Copilot\'s own modes have names and descriptions', (tester) async {
      final cop = {...session('copilot:1', status: 'idle'), 'provider': 'copilot', 'permission_mode': 'interactive'};
      final c = await pumpSession(tester, 'copilot:1', sessions: [cop]);
      c.inject('hello', {
        'sessions': [cop],
        'providers': [_prov('copilot', label: 'Copilot', caps: {'hooks': true, 'approvals': true, 'modes': ['interactive', 'plan', 'autopilot'], 'mode_switch': true})],
      });
      await tester.pump();
      expect(find.text('⏸ Interactive'), findsOneWidget, reason: 'the chip');
      await tester.tap(find.byKey(const ValueKey('mode-button')));
      await tester.pumpAndSettle();
      expect(find.text('⏵⏵ Autopilot'), findsOneWidget);
      expect(find.text('The agent keeps going on its own; anything that would need your approval is refused.'), findsOneWidget);
      expect(find.textContaining('Claude'), findsNothing);
      await tester.tap(find.text('⏵⏵ Autopilot'));
      await tester.pumpAndSettle();
      expect(c.sent('session.mode').single, {'key': 'copilot:1', 'mode': 'autopilot'});
      await finish(tester, c);
    });

    testWidgets('a placeholder at its prompt reads as ready, not as starting', (tester) async {
      final ph = {...session('antigravity:pending:%1', status: 'idle', pending: true), 'provider': 'antigravity', 'title': 'New Antigravity session'};
      final c = await pumpSession(tester, 'antigravity:pending:%1', sessions: [ph]);
      expect(find.text('Ready for your first message'), findsOneWidget);
      expect(find.text('Starting the session…'), findsNothing);
      expect(find.byType(CircularProgressIndicator), findsNothing);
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
    testWidgets('a session that ran outside every repository is resumed in its own folder', (tester) async {
      final c = _SpawnClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'features': {'claude': true}});
      // The machine offers /work/porthole; this session ran in the home
      // folder, which is no repository.
      final old = Session.fromJson({'key': 'claude:abc', 'id': 'abc', 'provider': 'claude', 'title': 'a plan made at home', 'cwd': '/home/me', 'status': 'exited', 'running': false});
      await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: NewSessionScreen(client: c, resume: old)));
      await tester.pump();
      await tester.pump();
      expect(find.byKey(const ValueKey('resume-folder')), findsOneWidget);
      expect(find.text('/home/me'), findsOneWidget);
      expect(find.text('Repository'), findsNothing);
      final resume = find.widgetWithText(FilledButton, 'Resume in tmux');
      expect(tester.widget<FilledButton>(resume).onPressed, isNotNull, reason: 'it can be resumed');
      await tester.ensureVisible(resume);
      await tester.tap(resume);
      await tester.pump();
      final sent = c.sent('session.spawn');
      expect(sent, hasLength(1));
      expect(sent.single['dir'], '/home/me');
      expect(sent.single['resume'], 'abc');
      c.close();
    });

    testWidgets('a session of a repository the machine offers is resumed there, as before', (tester) async {
      final c = _SpawnClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'features': {'claude': true}});
      final old = Session.fromJson({'key': 'claude:abc', 'id': 'abc', 'provider': 'claude', 'title': 't', 'cwd': '/work/porthole', 'status': 'exited', 'running': false});
      await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: NewSessionScreen(client: c, resume: old)));
      await tester.pump();
      await tester.pump();
      expect(find.byKey(const ValueKey('resume-folder')), findsNothing);
      expect(find.text('Repository'), findsOneWidget);
      final resume = find.widgetWithText(FilledButton, 'Resume in tmux');
      await tester.ensureVisible(resume);
      await tester.tap(resume);
      await tester.pump();
      expect(c.sent('session.spawn').single['dir'], '/work/porthole');
      c.close();
    });

    testWidgets('opening a selector puts the keyboard away, and so does a tap beside the fields', (tester) async {
      await _pumpNewSession(tester, {'features': {'claude': true, 'codex': true}});
      final prompt = find.widgetWithText(TextField, 'First prompt (optional)');
      await tester.scrollUntilVisible(prompt, 100, scrollable: find.byType(Scrollable).first);
      // A prompt is prose: the keyboard starts its sentences with a capital.
      expect(tester.widget<TextField>(prompt).textCapitalization, TextCapitalization.sentences);
      await tester.showKeyboard(prompt);
      await tester.pump();
      expect(tester.testTextInput.isVisible, isTrue);
      // The menu would open under the keyboard.
      await tester.tap(find.byKey(const ValueKey('mode-claude')));
      await tester.pumpAndSettle();
      expect(tester.testTextInput.isVisible, isFalse, reason: 'the mode menu opens with the keyboard down');
      await tester.tap(find.text('Plan mode').last);
      await tester.pumpAndSettle();
      expect(tester.testTextInput.isVisible, isFalse, reason: 'choosing does not bring it back');

      await tester.showKeyboard(prompt);
      await tester.pump();
      expect(tester.testTextInput.isVisible, isTrue);
      // The margin beside the form: nothing to tap there but the screen.
      await tester.tapAt(Offset(4, tester.getCenter(prompt).dy));
      await tester.pump();
      expect(tester.testTextInput.isVisible, isFalse, reason: 'a tap outside a field puts the keyboard away');
    });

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

    group('model and effort', () {
      const models = [
        {'id': 'fable', 'label': 'Fable (latest)'},
        {'id': 'opus', 'label': 'Opus (latest)'},
        {'id': 'claude-sonnet-5-5'},
      ];
      Map<String, dynamic> hello() => {
            'providers': [
              {..._prov('claude', label: 'Claude', caps: {..._claudeCaps, 'efforts': ['low', 'medium', 'high', 'xhigh', 'max']}), 'models': models},
              {
                ..._prov('codex', label: 'Codex', caps: {'hooks': true, 'efforts': ['low', 'high']}),
                'models': [
                  {'id': 'gpt-a', 'label': 'GPT A', 'efforts': ['low', 'high', 'ultra']},
                  {'id': 'gpt-b', 'label': 'GPT B'},
                ],
              },
            ],
          };

      Future<void> choose(WidgetTester tester, String field, String from, String to) async {
        await tester.ensureVisible(find.text(field));
        await tester.tap(find.descendant(of: find.ancestor(of: find.text(field), matching: find.byType(DropdownButtonFormField<String>)), matching: find.text(from)));
        await tester.pumpAndSettle();
        await tester.tap(find.text(to).last);
        await tester.pumpAndSettle();
      }

      Future<void> start(WidgetTester tester) async {
        // A focused text field scrolls itself into view first.
        FocusManager.instance.primaryFocus?.unfocus();
        await tester.pump();
        await tester.ensureVisible(find.text('Start in tmux'));
        await tester.pump(const Duration(milliseconds: 400));
        await tester.tap(find.text('Start in tmux'));
        await tester.pump();
      }

      setUp(() => SharedPreferences.setMockInitialValues({}));

      testWidgets('left alone, neither is sent', (tester) async {
        final c = await _pumpNewSession(tester, hello());
        expect(find.text('Model'), findsOneWidget);
        expect(find.text('Effort'), findsOneWidget);
        expect(find.text('Agent default'), findsNWidgets(2));
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'claude', 'dir': '/work/porthole'});
        c.close();
      });

      testWidgets('a daemon that lists none offers no choice', (tester) async {
        final c = await _pumpNewSession(tester, {
          'providers': [_prov('claude', label: 'Claude', caps: _claudeCaps)],
        });
        expect(find.text('Model'), findsNothing);
        expect(find.text('Effort'), findsNothing);
        c.close();
      });

      testWidgets('the chosen model and effort are sent, and remembered for that agent', (tester) async {
        var c = await _pumpNewSession(tester, hello());
        await choose(tester, 'Model', 'Agent default', 'Opus (latest)');
        await choose(tester, 'Effort', 'Agent default', 'Extra high');
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'claude', 'dir': '/work/porthole', 'model': 'opus', 'effort': 'xhigh'});
        c.close();
        await tester.pump();

        // The next time, the same agent starts from that choice; another
        // agent has its own.
        c = await _pumpNewSession(tester, hello());
        await tester.pump();
        expect(find.text('Opus (latest)'), findsOneWidget);
        expect(find.text('Extra high'), findsOneWidget);
        await tester.tap(find.text('Codex'));
        await tester.pump();
        await tester.pump();
        expect(find.text('Opus (latest)'), findsNothing);
        expect(find.text('Agent default'), findsNWidgets(2));
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'codex', 'dir': '/work/porthole'});
        c.close();
      });

      testWidgets('an agent that fronts several services lists each one\'s models under its name, and the model takes its own efforts', (tester) async {
        final c = await _pumpNewSession(tester, {
          'providers': [
            {
              ..._prov('opencode', label: 'OpenCode', caps: {'modes': ['build', 'plan'], 'mode_switch': true, 'model_switch': true, 'effort_switch': true}),
              'models': [
                {'id': 'venice/glm-5', 'label': 'GLM 5', 'group': 'Venice', 'efforts': ['low', 'high']},
                {'id': 'local/qwen', 'label': 'Qwen (local)', 'group': 'Workstation'},
                {'id': 'venice/kimi', 'label': 'Kimi', 'group': 'Venice'},
              ],
            },
          ],
        });
        // No effort until a model that has variants is chosen.
        expect(find.text('Effort'), findsNothing);
        await tester.tap(find.text('Agent default'));
        await tester.pumpAndSettle();
        // The services are headings in the list: shown, not chosen.
        expect(find.byKey(const ValueKey('model-group-Venice')), findsWidgets);
        expect(find.byKey(const ValueKey('model-group-Workstation')), findsWidgets);
        await tester.tap(find.text('Venice').last, warnIfMissed: false);
        await tester.pumpAndSettle();
        expect(find.text('Kimi'), findsWidgets, reason: 'a heading does not close the list');
        await tester.tap(find.text('GLM 5').last);
        await tester.pumpAndSettle();
        await choose(tester, 'Effort', 'Agent default', 'High');
        await choose(tester, 'Permission mode', 'Build (ask as your rules say)', 'Plan mode');
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'opencode', 'dir': '/work/porthole', 'permission_mode': 'plan', 'model': 'venice/glm-5', 'effort': 'high'});
        c.close();
      });

      testWidgets('a model without a label shows its id', (tester) async {
        final c = await _pumpNewSession(tester, hello());
        await choose(tester, 'Model', 'Agent default', 'claude-sonnet-5-5');
        await start(tester);
        expect(c.sent('session.spawn').single['model'], 'claude-sonnet-5-5');
        c.close();
      });

      testWidgets('a model name can be typed, and comes back as typed', (tester) async {
        var c = await _pumpNewSession(tester, hello());
        expect(find.byKey(const ValueKey('model-name')), findsNothing);
        await choose(tester, 'Model', 'Agent default', 'Custom…');
        await tester.enterText(find.byKey(const ValueKey('model-name')), ' opus[1m] ');
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'claude', 'dir': '/work/porthole', 'model': 'opus[1m]'});
        c.close();
        await tester.pump();

        c = await _pumpNewSession(tester, hello());
        await tester.pump();
        expect(find.text('Custom…'), findsOneWidget);
        expect(tester.widget<TextField>(find.byKey(const ValueKey('model-name'))).controller!.text, 'opus[1m]');
        c.close();
      });

      testWidgets("a model's own efforts replace the agent's, and one it lacks is dropped", (tester) async {
        final c = await _pumpNewSession(tester, hello());
        await tester.tap(find.text('Codex'));
        await tester.pump();
        await tester.pump();
        await choose(tester, 'Model', 'Agent default', 'GPT A');
        await choose(tester, 'Effort', 'Agent default', 'Ultra');
        // GPT B has no list of its own: the agent's two efforts apply.
        await choose(tester, 'Model', 'GPT A', 'GPT B');
        expect(find.text('Ultra'), findsNothing);
        await start(tester);
        expect(c.sent('session.spawn').single, {'provider': 'codex', 'dir': '/work/porthole', 'model': 'gpt-b'});
        c.close();
      });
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
