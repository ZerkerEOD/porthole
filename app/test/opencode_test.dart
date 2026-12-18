import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/models.dart';
import 'package:porthole/providers.dart';
import 'package:porthole/widgets/session_tile.dart';
import 'package:porthole/widgets/usage_card.dart';

import 'fakes.dart';

const key = 'opencode:ses_1';

const _caps = {
  'approvals': true,
  'questions': true,
  'modes': ['build', 'plan'],
  'mode_switch': true,
  'model_switch': true,
  'effort_switch': true,
};

Map<String, dynamic> _opencode({List<Map<String, dynamic>>? models}) => {
      'id': 'opencode',
      'label': 'OpenCode',
      'enabled': true,
      'installed': true,
      'caps': _caps,
      'models': models ??
          [
            {'id': 'venice/glm-5', 'label': 'GLM 5', 'group': 'Venice', 'efforts': ['low', 'high']},
            {'id': 'local/qwen', 'label': 'Qwen (local)', 'group': 'Workstation'},
            {'id': 'venice/kimi', 'label': 'Kimi', 'group': 'Venice'},
          ],
    };

Future<FakeClient> open(WidgetTester tester, {String model = 'venice/glm-5', Map<String, dynamic> features = const {}, Map<String, dynamic> over = const {}}) async {
  final c = FakeClient();
  c.inject('hello', {
    'name': 'desk',
    'version': '1',
    'features': features,
    'providers': [_opencode()],
    'sessions': [
      {...session(key, status: 'idle'), 'provider': 'opencode', 'model': model, 'permission_mode': 'build', ...over},
    ],
  });
  await tester.pumpWidget(MaterialApp(home: buildSession(c, key)));
  await tester.pump();
  await tester.pump();
  return c;
}

Future<void> menu(WidgetTester tester, String entry) async {
  await tester.tap(find.byType(PopupMenuButton<String>));
  await tester.pumpAndSettle();
  await tester.tap(find.text(entry));
  await tester.pumpAndSettle();
}

void main() {
  test('OpenCode is an agent the app knows, and a model says which service runs it', () {
    final p = providersFromHello({
      'providers': [_opencode()],
    })['opencode']!;
    expect(p.known, isTrue);
    expect(p.label, 'OpenCode');
    expect(p.color, isNot(providerFallback('never-heard-of').color));
    expect(p.caps.modes, ['build', 'plan']);
    expect([for (final m in p.models) m.group], ['Venice', 'Workstation', 'Venice']);
    // Each service where its first model stands, its models together.
    expect([for (final (g, list) in modelGroups(p.models)) '$g: ${[for (final m in list) m.display].join(', ')}'], ['Venice: GLM 5, Kimi', 'Workstation: Qwen (local)']);
    // A list without services is one run with no name.
    final plain = modelGroups(const [ModelInfo(id: 'a'), ModelInfo(id: 'b')]);
    expect(plain, hasLength(1));
    expect(plain.single.$1, '');
    expect(PermissionMode.named(const ['build', 'plan']).map((m) => m.label), ['Build', 'Plan']);
    expect(PermissionMode.named(const ['build']).single.description, isNotEmpty);
  });

  testWidgets('the model sheet lists models under their service, with the efforts of the model the session is on', (tester) async {
    final c = await open(tester);
    await menu(tester, 'Model and effort…');
    expect(find.byKey(const ValueKey('model-group-Venice')), findsOneWidget);
    expect(find.byKey(const ValueKey('model-group-Workstation')), findsOneWidget);
    expect(tester.getTopLeft(find.byKey(const ValueKey('model-group-Venice'))).dy, lessThan(tester.getTopLeft(find.byKey(const ValueKey('model-venice/kimi'))).dy));
    expect(tester.getTopLeft(find.byKey(const ValueKey('model-venice/kimi'))).dy, lessThan(tester.getTopLeft(find.byKey(const ValueKey('model-group-Workstation'))).dy));
    expect(find.descendant(of: find.byKey(const ValueKey('model-venice/glm-5')), matching: find.byIcon(Icons.radio_button_checked)), findsOneWidget);
    // The variants of GLM 5, which the session is on.
    expect(find.byKey(const ValueKey('effort-low')), findsOneWidget);
    expect(find.byKey(const ValueKey('effort-high')), findsOneWidget);
    // Nothing is typed for this agent.
    expect(find.textContaining('typed into the session'), findsNothing);
    expect(find.textContaining("takes effect from the agent's next reply"), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('model-local/qwen')));
    await tester.pumpAndSettle();
    expect(c.sent('session.model').single, {'key': key, 'model': 'local/qwen'});
    await finish(tester, c);
  });

  testWidgets('the model has a line of its own under the title: service, model and effort, and a tap changes it', (tester) async {
    final c = await open(tester, over: {'effort': 'high'});
    final line = find.byKey(const ValueKey('session-model-line'));
    expect(find.descendant(of: line, matching: find.text('Venice · glm-5 · High')), findsOneWidget);
    expect(find.descendant(of: line, matching: find.byIcon(Icons.expand_more)), findsOneWidget);
    // The crowded line above no longer carries it.
    final subtitle = tester.widget<Text>(find.descendant(of: find.byKey(const ValueKey('session-subtitle')), matching: find.byType(Text)));
    expect(subtitle.data, isNot(contains('glm-5')));
    await tester.tap(line);
    await tester.pumpAndSettle();
    expect(find.text('Model and effort'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('model-local/qwen')));
    await tester.pumpAndSettle();
    expect(c.sent('session.model').single, {'key': key, 'model': 'local/qwen'});
    // The session as the machine reports it afterwards: another service,
    // a model with no effort.
    c.inject('session.upsert', {...session(key, status: 'idle'), 'provider': 'opencode', 'model': 'local/qwen', 'permission_mode': 'build'});
    await tester.pump();
    expect(find.descendant(of: line, matching: find.text('Workstation · qwen')), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('a model the machine does not list is named by its service id, and a read-only session only shows it', (tester) async {
    final c = await open(tester, model: 'lab/qwen-next', over: {'controllable': false, 'effort': 'low'});
    final line = find.byKey(const ValueKey('session-model-line'));
    expect(find.descendant(of: line, matching: find.text('lab · qwen-next · Low')), findsOneWidget);
    expect(find.descendant(of: line, matching: find.byIcon(Icons.expand_more)), findsNothing);
    await tester.tap(line, warnIfMissed: false);
    await tester.pumpAndSettle();
    expect(find.text('Model and effort'), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a session whose model is not known yet has no model line', (tester) async {
    final c = await open(tester, model: '');
    expect(find.byKey(const ValueKey('session-model-line')), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a model without variants offers no effort', (tester) async {
    final c = await open(tester, model: 'local/qwen');
    await menu(tester, 'Model and effort…');
    expect(find.byKey(const ValueKey('effort-low')), findsNothing);
    expect(find.text('Effort'), findsNothing);
    await finish(tester, c);
  });

  testWidgets('the mode sheet offers the agents OpenCode has', (tester) async {
    final c = await open(tester);
    await tester.tap(find.byKey(const ValueKey('mode-button')));
    await tester.pumpAndSettle();
    // On the session's own chip, which shows the mode it is in, and in the sheet.
    expect(find.text('⏵ Build'), findsNWidgets(2));
    expect(find.text('⏸ Plan'), findsOneWidget);
    expect(find.textContaining('Accept edits'), findsNothing);
    expect(find.textContaining('Shift+Tab'), findsNothing);
    await tester.tap(find.text('⏸ Plan'));
    await tester.pumpAndSettle();
    expect(c.sent('session.mode').single, {'key': key, 'mode': 'plan'});
    await finish(tester, c);
  });

  testWidgets('Interrupt asks the machine to stop the turn where it can, and sends Escape where it cannot', (tester) async {
    var c = await open(tester, features: {'interrupt': true});
    await menu(tester, 'Interrupt (Esc)');
    expect(c.sent('session.interrupt').single, {'key': key});
    expect(c.sent('session.keys'), isEmpty);
    await finish(tester, c);
    c = await open(tester);
    await menu(tester, 'Interrupt (Esc)');
    expect(c.sent('session.interrupt'), isEmpty);
    expect(c.sent('session.keys').single, {'key': key, 'keys': ['Escape']});
    await finish(tester, c);
  });

  testWidgets('models read after the app connected replace the list', (tester) async {
    final c = await open(tester);
    c.inject('providers.update', {
      'providers': [
        _opencode(models: [
          {'id': 'openrouter/x', 'label': 'X', 'group': 'OpenRouter'},
        ]),
      ],
    });
    await tester.pump();
    expect([for (final m in c.provider('opencode').models) m.id], ['openrouter/x']);
    expect(c.provider('opencode').caps.modes, ['build', 'plan']);
    // An empty message changes nothing.
    c.inject('providers.update', {'providers': const []});
    expect(c.providers, isNotEmpty);
    await finish(tester, c);
  });

  testWidgets("a request with OpenCode's own choices: three buttons on the card, Allow and Deny in the list", (tester) async {
    final c = await open(tester, over: {'status': 'waiting_permission'});
    final req = {
      'id': 'api:$key:per_1',
      'session_key': key,
      'tool_name': 'shell',
      'created_at': '2026-01-01T00:00:00Z',
      'recovered': true,
      'detail': 'date -u +%s',
      'options': ['Allow once', 'Always allow date * in this project', 'Reject'],
    };
    c.inject('permission.pending', req);
    await tester.pump();
    expect(find.widgetWithText(FilledButton, 'Allow once'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, 'Always allow date * in this project'), findsOneWidget);
    expect(find.widgetWithText(TextButton, 'Reject'), findsOneWidget);
    expect(find.text('date -u +%s'), findsOneWidget);
    await tester.tap(find.text('Always allow date * in this project'));
    await tester.pump();
    expect(c.sent('permission.answer').single, {'id': 'api:$key:per_1', 'option': 1});
    await tester.tap(find.text('Reject'));
    await tester.pump();
    expect(c.sent('permission.answer').last, {'id': 'api:$key:per_1', 'option': 2});
    await finish(tester, c);

    // In the session list it is a request to allow or deny, not a question
    // that can only be skipped.
    final c2 = FakeClient();
    c2.inject('hello', {'name': 'desk', 'version': '1', 'providers': [_opencode()], 'sessions': [{...session(key), 'provider': 'opencode'}]});
    await tester.pumpWidget(MaterialApp(home: Scaffold(body: PermissionBanner(client: c2, req: PermissionRequest.fromJson(req)))));
    expect(find.text('Skip'), findsNothing);
    await tester.tap(find.widgetWithText(FilledButton, 'Allow'));
    await tester.pump();
    expect(c2.sent('permission.answer').single, {'id': 'api:$key:per_1', 'behavior': 'allow'});
    await finish(tester, c2);
  });

  testWidgets('the usage card names the services and says the cost was recorded', (tester) async {
    Map<String, dynamic> w(int n) => {'input': n, 'output': n, 'messages': 1, 'sessions': 1};
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SingleChildScrollView(
          child: UsageCard(usage: {
            'today': w(10),
            'd7': w(20),
            'd30': w(30),
            'cost': {'today': 0.5, 'd7': 1.25, 'd30': 2, 'source': 'recorded'},
            'models': [
              {'model': 'venice/glm-5', 'group': 'Venice', 'label': 'glm-5', 'today': w(6), 'd7': w(12), 'd30': w(18)},
              {'model': 'local/qwen', 'group': 'Workstation', 'label': 'qwen', 'today': w(3), 'd7': w(6), 'd30': w(9)},
              {'model': 'venice/kimi', 'group': 'Venice', 'label': 'kimi', 'today': w(1), 'd7': w(2), 'd30': w(3)},
            ],
          }),
        ),
      ),
    ));
    expect(find.text('Cost'), findsOneWidget);
    expect(find.text('Cost (estimate)'), findsNothing);
    expect(find.text('The cost is what the agent recorded for its replies.'), findsOneWidget);
    expect(find.byKey(const ValueKey('usage-group-Venice')), findsOneWidget);
    expect(find.byKey(const ValueKey('usage-group-Workstation')), findsOneWidget);
    // Under a service the model goes by its own name.
    expect(find.text('glm-5'), findsOneWidget);
    expect(find.text('kimi'), findsOneWidget);
    expect(find.text('venice/glm-5'), findsNothing);
    final venice = tester.getTopLeft(find.byKey(const ValueKey('usage-group-Venice'))).dy;
    final box = tester.getTopLeft(find.byKey(const ValueKey('usage-group-Workstation'))).dy;
    expect(venice, lessThan(tester.getTopLeft(find.text('kimi')).dy));
    expect(tester.getTopLeft(find.text('kimi')).dy, lessThan(box));

    // An agent with prices set by the owner still reads as an estimate.
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: UsageCard(usage: {'today': w(1), 'd7': w(1), 'd30': w(1), 'cost': {'today': 1, 'd7': 1, 'd30': 1}, 'models': [{'model': 'm', 'today': w(1), 'd7': w(1), 'd30': w(1)}]}),
      ),
    ));
    expect(find.text('Cost (estimate)'), findsOneWidget);
  });

  test("a question asked with another agent's tool is a question, and its several-answers flag is read", () {
    final t = ToolUse.fromJson({
      'id': 'c1',
      'name': 'question',
      'input': {
        'questions': [
          {'question': 'Which fruits?', 'header': 'Fruit', 'multiple': true, 'options': [{'label': 'apple'}]},
        ],
      },
    });
    expect(t.isQuestion, isTrue);
    expect(PendingQuestion.fromToolUse(t).questions.single.multiSelect, isTrue);
  });
}
