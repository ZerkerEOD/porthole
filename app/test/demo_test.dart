import 'package:flutter/material.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/providers.dart';
import 'package:porthole/demo/demo_client.dart';
import 'package:porthole/demo/fixture.dart' as fx;
import 'package:porthole/models.dart';
import 'package:porthole/push.dart';
import 'package:porthole/screens/home.dart';
import 'package:porthole/store.dart';
import 'package:provider/provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    FlutterSecureStorage.setMockInitialValues({});
  });

  test('relay URL parsing keeps the credential out of the base', () {
    final t = RelayTarget.parse('https://PH-7K3M-Q9ZD-X2VH-R8TB@relay.example')!;
    expect(t.base.toString(), 'https://relay.example');
    expect(t.credential, 'PH-7K3M-Q9ZD-X2VH-R8TB');
    expect(t.host, 'relay.example');
    expect(RelayTarget.parse('relay.example/base/')!.base.path, '/base');
    expect(RelayTarget.parse('http://relay.example'), isNull);
    expect(RelayTarget.parse('https://relay.example/?x=1'), isNull);
    expect(RelayTarget.parse(''), isNull);
  });

  test('demo client answers requests from the fixture without a network', () async {
    final c = DemoDaemonClient(fx.demoDaemonInfo());
    await c.connect();
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(c.online, isTrue);
    expect(c.daemonName, 'demo-box');
    expect(c.sessions.keys, containsAll([fx.claude1, fx.claude2, fx.codex1, fx.opencode1, fx.claude0, fx.codex0, fx.antigravity0, fx.copilot0, fx.local0]));
    // The owner's own agent is listed after its base, in its own colour.
    expect(c.providers.keys.toList(), ['claude', 'local', 'codex', 'antigravity', 'copilot', 'opencode']);
    // OpenCode fronts other services: its models say which one runs them,
    // and its modes are its own agents.
    expect(modelGroups(c.provider('opencode').models).map((g) => '${g.$1}: ${g.$2.length}'), ['Hosted: 3', 'Workstation: 1']);
    expect(c.provider('opencode').caps.modes, ['build', 'plan']);
    expect(c.sessions[fx.opencode1]?.permissionMode, 'build');
    expect((await c.subscribe(fx.opencode1)).$1.where((e) => e.type == 'tool.use').map((e) => e.tool?.name), ['read', 'edit', 'shell']);
    expect(c.provider('local').base, 'claude');
    expect(c.provider('local').label, 'Local model');
    expect(c.sessions[fx.claude2]?.status, 'waiting_input');
    expect(c.sessions.values.where((s) => !s.running).length, 5, reason: 'five history entries');
    expect(c.provider('antigravity').caps.modes, ['default', 'accept-edits', 'plan', 'auto']);
    expect(c.provider('copilot').caps.modes, ['interactive', 'plan', 'autopilot']);
    expect(c.startableProviders.map((p) => p.id), ['claude', 'local', 'codex', 'antigravity', 'copilot', 'opencode']);
    final (evs, more) = await c.subscribe(fx.claude1);
    expect(more, isFalse);
    expect(evs.map((e) => e.type), containsAll(['assistant.thinking', 'tool.use', 'tool.result']));
    final screen = await c.subscribePane(fx.claude2);
    expect(screen?.lines.length, 24);
    expect(screen?.lines.any((l) => l.contains('Keep the radios')), isTrue);
    await c.unsubscribePane(fx.claude2);
    final s = await c.spawn(provider: 'codex', dir: '/home/dev/src/porthole/app', prompt: 'Tidy the imports');
    expect(c.sessions[s.key]?.title, 'Tidy the imports');
    final repos = await c.repos();
    expect(repos.map((r) => r.name), contains('porthole/daemon'));
    c.close();
  });

  test('the demo lists its terminals and closes panes, tabs and sessions', () async {
    final c = DemoDaemonClient(fx.demoDaemonInfo());
    await c.connect();
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(c.hasTerminals, isTrue);
    expect(c.canClose, isTrue);
    expect(c.terminals.map((t) => t.id), ['crabitty', 'tmux']);
    expect(c.defaultTerminal, 'crabitty');
    expect(c.sessions[fx.claude1]?.terminal, 'crabitty');
    expect(c.sessions[fx.codex1]?.terminal, 'tmux');

    var ts = await c.listTerminals();
    expect(ts.map((t) => '${t.terminal}:${t.name}'), ['crabitty:daemon', 'crabitty:app', 'tmux:ph-codex-1', 'tmux:scratch', 'tmux:ph-opencode-1']);
    // Every running agent of the machine has its pane in the list.
    final agentPanes = {for (final t in ts) for (final p in t.panes) if (p.kind == 'agent') p.sessionKey: p.paneId};
    for (final s in c.sessions.values.where((s) => s.running)) {
      expect(agentPanes[s.key], s.paneId, reason: s.key);
    }

    // A stray pane goes and nothing else changes.
    final scratch = ts.firstWhere((t) => t.name == 'scratch');
    await c.closeTerminal(scratch.panes.firstWhere((p) => p.program == 'htop'), CloseScope.pane);
    ts = await c.listTerminals();
    expect(ts.firstWhere((t) => t.name == 'scratch').paneCount, 1);
    // Closing it again is refused, as the daemon refuses a pane that is gone.
    await expectLater(c.closeTerminal(scratch.panes.firstWhere((p) => p.program == 'htop'), CloseScope.pane), throwsStateError);

    // Closing an agent's whole session ends the agent and takes the other tab.
    await c.closeSession(fx.claude1, CloseScope.session);
    await Future<void>.delayed(const Duration(milliseconds: 50));
    expect(c.sessions[fx.claude1]?.running, isFalse);
    expect(c.sessions[fx.claude1]?.status, 'exited');
    ts = await c.listTerminals();
    expect(ts.any((t) => t.name == 'daemon'), isFalse);
    expect(c.sessions[fx.claude2]?.running, isTrue);

    // A session started from the demo lands in the default terminal.
    final s = await c.spawn(provider: 'claude', dir: '/home/dev/src/porthole', prompt: 'Hello');
    expect(c.sessions[s.key]?.terminal, 'crabitty');
    c.close();

    final b = DemoDaemonClient(fx.demoBuildBoxInfo());
    await b.connect();
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(b.terminals.map((t) => t.id), ['tmux']);
    expect((await b.listTerminals()).every((t) => t.terminal == 'tmux'), isTrue);
    b.close();
  });

  test('build-box is a second demo machine with its own sessions and repos', () async {
    final c = DemoDaemonClient(fx.demoBuildBoxInfo());
    expect(fx.isDemoDaemonId(c.info.id), isTrue);
    expect(fx.demoDaemonInfos().map((d) => d.id), [fx.demoDaemonId, fx.demoBuildBoxId]);
    await c.connect();
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(c.online, isTrue);
    expect(c.daemonName, 'build-box');
    expect(c.sessions.keys, containsAll([fx.bbClaude1, fx.bbCodex1]));
    expect(c.sessions.keys, isNot(contains(fx.claude1)));
    final (evs, _) = await c.subscribe(fx.bbClaude1);
    expect(evs.map((e) => e.type), contains('assistant.thinking'));
    final repos = await c.repos();
    expect(repos.map((r) => r.name), contains('porthole/relay'));
    // Only demo-box raises the scripted permission prompt.
    await Future<void>.delayed(const Duration(seconds: 5));
    expect(c.permissions, isEmpty);
    c.close();
  });

  // The store-asset flow (integration_test/demo_flow_test.dart) only runs on
  // a phone simulator. This walks the screens it added with the same
  // finders, so a renamed label breaks here first.
  testWidgets('the demo shows the setup link, Terminals and Close', (tester) async {
    tester.view.physicalSize = const Size(1290, 2796);
    tester.view.devicePixelRatio = 3;
    addTearDown(tester.view.reset);
    DemoDaemonClient.permissionDelay = const Duration(days: 1);
    addTearDown(() => DemoDaemonClient.permissionDelay = const Duration(seconds: 4));
    Future<void> frames(int n) async {
      for (var i = 0; i < n; i++) {
        await tester.pump(const Duration(milliseconds: 250));
      }
    }

    final store = AppStore();
    await store.load();
    await tester.pumpWidget(ChangeNotifierProvider.value(value: store, child: const MaterialApp(home: HomeScreen())));
    await tester.pump();
    expect(find.byKey(const ValueKey('setup-pair')), findsOneWidget);
    expect(find.text('Porthole is a remote for your own computer'), findsOneWidget);
    await tester.tap(find.text('Try the demo'));
    await tester.pump(const Duration(milliseconds: 600));

    // Terminals, from the machine's menu.
    await tester.tap(find.byType(PopupMenuButton<String>).first);
    await frames(3);
    await tester.tap(find.text('Terminals'), warnIfMissed: false);
    await frames(8);
    expect(find.text('scratch'), findsOneWidget);
    expect(find.textContaining('Crabitty'), findsWidgets);
    await tester.pageBack();
    await frames(4);

    // Close… on an agent that shares its Crabitty session with other panes.
    await tester.tap(find.text('Add rate limiting to the pairing endpoint'));
    await frames(6);
    await tester.tap(find.descendant(of: find.byType(AppBar), matching: find.byType(PopupMenuButton<String>)).last);
    await frames(3);
    await tester.tap(find.text('Close…'), warnIfMissed: false);
    await frames(6);
    expect(find.text('The whole session'), findsOneWidget);
    expect(find.text('Its tab'), findsOneWidget);
    await tester.tap(find.widgetWithText(TextButton, 'Cancel'));
    await frames(3);
    await tester.pageBack();
    await frames(4);

    // The OpenCode session: its model line, the models under their service,
    // and Build and Plan as its modes.
    await tester.tap(find.text('Add a --json flag to the sessions command'));
    await frames(6);
    final line = find.byKey(const ValueKey('session-model-line'));
    expect(find.descendant(of: line, matching: find.text('Hosted · atlas-large · High')), findsOneWidget);
    await tester.tap(line);
    await frames(4);
    expect(find.byKey(const ValueKey('model-group-Hosted')), findsOneWidget);
    expect(find.byKey(const ValueKey('model-group-Workstation')), findsOneWidget);
    tester.state<NavigatorState>(find.byType(Navigator)).pop();
    await frames(4);
    await tester.tap(find.byKey(const ValueKey('mode-button')));
    await frames(4);
    expect(find.text('⏸ Plan'), findsOneWidget);
    tester.state<NavigatorState>(find.byType(Navigator)).pop();
    await frames(4);
    await tester.pageBack();
    await frames(4);

    // Accounts, by the title the flow waits for.
    await tester.tap(find.byType(PopupMenuButton<String>).first);
    await frames(3);
    await tester.tap(find.text('Accounts & usage'), warnIfMissed: false);
    await frames(6);
    expect(find.textContaining('Accounts & usage ·'), findsOneWidget);
    // Token counts for Claude Code, and the owner's own agent with its cost.
    expect(find.byKey(const ValueKey('usage-claude')), findsOneWidget);
    await tester.scrollUntilVisible(find.byKey(const ValueKey('usage-local')), 300, scrollable: find.byType(Scrollable).last);
    expect(find.descendant(of: find.byKey(const ValueKey('usage-local')), matching: find.text('Cost (estimate)')), findsOneWidget);
    // OpenCode's cost is its own record, and its models stand under their service.
    await tester.scrollUntilVisible(find.byKey(const ValueKey('usage-opencode')), 200, scrollable: find.byType(Scrollable).last);
    expect(find.descendant(of: find.byKey(const ValueKey('usage-opencode')), matching: find.text('Cost')), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('usage-opencode')), matching: find.byKey(const ValueKey('usage-group-Hosted'))), findsOneWidget);

    await store.remove(fx.demoDaemonInfo());
    await store.remove(fx.demoBuildBoxInfo());
    await tester.pump(const Duration(seconds: 1));
  });

  testWidgets('Try the demo adds a machine whose permission can be approved', (tester) async {
    final store = AppStore();
    await store.load();
    await tester.pumpWidget(ChangeNotifierProvider.value(value: store, child: const MaterialApp(home: HomeScreen())));
    await tester.pump();
    expect(find.text('Try the demo'), findsOneWidget);
    await tester.tap(find.text('Try the demo'));
    await tester.pump(const Duration(milliseconds: 600));
    expect(store.hasDemo, isTrue);
    expect(find.text('Add rate limiting to the pairing endpoint'), findsOneWidget);
    expect(find.text('Fix flaky websocket reconnect test'), findsOneWidget);

    await tester.pump(const Duration(seconds: 5));
    expect(find.textContaining('wants to run Bash'), findsOneWidget);
    await tester.tap(find.text('Allow'));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.textContaining('wants to run Bash'), findsNothing);
    final client = store.clients[fx.demoDaemonId]!;
    expect(client.permissions, isEmpty);
    expect(client.sessions[fx.claude1]?.status, 'busy');
    await tester.pump(const Duration(seconds: 3));
    expect(client.sessions[fx.claude1]?.status, 'idle');

    await store.remove(fx.demoDaemonInfo());
    expect(store.hasDemo, isFalse);
    await tester.pump();
  });

  test('demo machine info survives a round-trip like any other machine', () {
    final back = DaemonInfo.fromJson(fx.demoDaemonInfo().toJson());
    expect(back.id, fx.demoDaemonId);
    expect(back.hosts, ['demo']);
  });
}
