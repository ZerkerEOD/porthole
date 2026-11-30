import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/providers.dart';

import 'fakes.dart';

const key = 'claude:m1';

const _caps = {
  'hooks': true,
  'approvals': true,
  'questions': true,
  'modes': ['default', 'plan', 'acceptEdits', 'auto'],
  'mode_switch': true,
  'efforts': ['low', 'medium', 'high', 'xhigh', 'max'],
  'model_switch': true,
  'effort_switch': true,
  'switch_persists': true,
};

Map<String, dynamic> _claude([Map<String, dynamic> caps = _caps]) => {
      'id': 'claude',
      'label': 'Claude',
      'enabled': true,
      'installed': true,
      'caps': caps,
      'models': [
        {'id': 'fable', 'label': 'Fable (latest)'},
        {'id': 'opus', 'label': 'Opus (latest)'},
        {'id': 'claude-sonnet-5-5'},
      ],
    };

Future<FakeClient> open(WidgetTester tester, {Map<String, dynamic>? provider, Map<String, dynamic> over = const {}}) async {
  final c = FakeClient();
  c.inject('hello', {
    'name': 'desk',
    'version': '1',
    'providers': [provider ?? _claude()],
    'sessions': [
      {...session(key, status: 'idle'), 'model': 'claude-sonnet-5-5', ...over},
    ],
  });
  await tester.pumpWidget(MaterialApp(home: buildSession(c, key)));
  await tester.pump();
  await tester.pump();
  return c;
}

Future<void> openSheet(WidgetTester tester) async {
  await tester.tap(find.byType(PopupMenuButton<String>));
  await tester.pumpAndSettle();
  await tester.tap(find.text('Model and effort…'));
  await tester.pumpAndSettle();
}

void main() {
  test('the switch capabilities are read from hello', () {
    final p = providersFromHello({
      'providers': [
        _claude(),
        {'id': 'codex', 'caps': {'hooks': true}},
      ],
    });
    expect(p['claude']!.caps.modelSwitch, isTrue);
    expect(p['claude']!.caps.effortSwitch, isTrue);
    expect(p['claude']!.caps.switchPersists, isTrue);
    expect(p['codex']!.caps.modelSwitch, isFalse);
    expect(p['codex']!.caps.effortSwitch, isFalse);
  });

  testWidgets('the sheet lists the models with the current one checked, and sets the one tapped', (tester) async {
    final c = await open(tester);
    await openSheet(tester);
    expect(find.text('Running on claude-sonnet-5-5'), findsOneWidget);
    expect(find.text('Fable (latest)'), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('model-claude-sonnet-5-5')), matching: find.byIcon(Icons.radio_button_checked)), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('model-fable')), matching: find.byIcon(Icons.radio_button_off)), findsOneWidget);
    // The agent keeps the change for new sessions as well, and the sheet says so.
    expect(find.textContaining('Claude Code also keeps it as the default for new sessions'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('model-opus')));
    await tester.pumpAndSettle();
    expect(c.sent('session.model').single, {'key': key, 'model': 'opus'});
    expect(find.text('Model set to Model opus'), findsOneWidget, reason: "the agent's own name for it is shown");
    await finish(tester, c);
  });

  testWidgets('an effort is set from the same sheet', (tester) async {
    final c = await open(tester);
    await openSheet(tester);
    await tester.tap(find.byKey(const ValueKey('effort-xhigh')));
    await tester.pumpAndSettle();
    expect(c.sent('session.effort').single, {'key': key, 'effort': 'xhigh'});
    expect(c.sent('session.model'), isEmpty);
    expect(find.text('Effort set to Extra high'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('a model can be named by hand', (tester) async {
    final c = await open(tester);
    await openSheet(tester);
    await tester.tap(find.byKey(const ValueKey('model-custom')));
    await tester.pump();
    await tester.enterText(find.byKey(const ValueKey('model-switch-name')), ' opus[1m] ');
    await tester.pump();
    await tester.tap(find.text('Set'));
    await tester.pumpAndSettle();
    expect(c.sent('session.model').single['model'], 'opus[1m]');
    await finish(tester, c);
  });

  testWidgets("a refusal is shown in the agent's words and nothing else changes", (tester) async {
    final c = await open(tester);
    c.refuseSetting = "Model 'opus' is not available on this plan";
    await openSheet(tester);
    await tester.tap(find.byKey(const ValueKey('model-opus')));
    await tester.pumpAndSettle();
    expect(find.text("Not changed: Model 'opus' is not available on this plan"), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('tapping the status line opens the sheet too', (tester) async {
    final c = await open(tester);
    await tester.tap(find.byKey(const ValueKey('session-subtitle')));
    await tester.pumpAndSettle();
    expect(find.text('Model and effort'), findsOneWidget);
    await tester.tapAt(const Offset(10, 10));
    await tester.pumpAndSettle();
    await finish(tester, c);
  });

  testWidgets('a session that is working says to wait and sends nothing', (tester) async {
    final c = await open(tester, over: {'status': 'busy'});
    // A working session animates its status glyph, so nothing ever settles.
    await tester.tap(find.byType(PopupMenuButton<String>));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    await tester.tap(find.text('Model and effort…'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.textContaining('can be changed once it is back at its prompt'), findsOneWidget);
    expect(find.text('Model and effort'), findsNothing);
    expect(c.sent('session.model'), isEmpty);
    await finish(tester, c);
  });

  testWidgets('an agent that cannot switch has no such entry', (tester) async {
    for (final provider in [
      _claude({..._caps, 'model_switch': false, 'effort_switch': false}),
      {'id': 'claude', 'label': 'Claude', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
    ]) {
      final c = await open(tester, provider: provider);
      await tester.tap(find.byType(PopupMenuButton<String>));
      await tester.pumpAndSettle();
      expect(find.text('Model and effort…'), findsNothing);
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('session-subtitle')), warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(find.text('Model and effort'), findsNothing);
      await finish(tester, c);
    }
  });

  testWidgets('an agent that switches effort only offers no models', (tester) async {
    final c = await open(tester, provider: _claude({..._caps, 'model_switch': false, 'switch_persists': false}));
    await openSheet(tester);
    expect(find.byKey(const ValueKey('model-fable')), findsNothing);
    expect(find.byKey(const ValueKey('model-custom')), findsNothing);
    expect(find.byKey(const ValueKey('effort-low')), findsOneWidget);
    expect(find.textContaining('also keeps it as the default'), findsNothing);
    await tester.tapAt(const Offset(10, 10));
    await tester.pumpAndSettle();
    await finish(tester, c);
  });

  testWidgets('a session outside tmux has no entry: nothing can be typed into it', (tester) async {
    final c = await open(tester, over: {'controllable': false, 'pane_id': '', 'tmux_session': ''});
    await tester.tap(find.byType(PopupMenuButton<String>));
    await tester.pumpAndSettle();
    expect(find.text('Model and effort…'), findsNothing);
    await tester.tapAt(const Offset(10, 10));
    await tester.pumpAndSettle();
    await finish(tester, c);
  });
}
