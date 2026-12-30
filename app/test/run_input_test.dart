import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/widgets/run_card.dart';
import 'package:porthole/widgets/terminal.dart';

import 'fakes.dart';

const key = 'claude:ri1';
const secret = 'Tr0ub4dor&3';

/// A machine that refuses a password when [refuse] is set, as it does when
/// the window is not reading a hidden line.
class _RunClient extends FakeClient {
  String? refuse;

  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    if (type == 'run.input' && refuse != null && payload?['secret'] == true) {
      requests.add((type, payload ?? const {}));
      await null;
      throw StateError(refuse!);
    }
    return super.request(type, payload);
  }
}

Map<String, dynamic> run({String state = 'running', String wants = ''}) => {
      'key': key,
      'id': 'r1',
      'command': 'sudo -v',
      'state': state,
      'tail': '',
      'started_at': DateTime.now().subtract(const Duration(seconds: 5)).toUtc().toIso8601String(),
      if (state != 'running') 'ended_at': DateTime.now().toUtc().toIso8601String(),
      'fed': false,
      'queued': false,
      'pane_id': '%42',
      'device': 'phone',
      if (wants.isNotEmpty) 'wants': wants,
    };

const _typing = {'run_input': true};

/// Lets a sheet open or close. The card of a running command has a spinner
/// that never comes to rest, so there is nothing to settle on.
Future<void> settle(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 500));
  await tester.pump(const Duration(milliseconds: 500));
}

void main() {
  testWidgets('a command waiting for a password says so on its card, and the entry sends it once and keeps nothing', (tester) async {
    final c = _RunClient();
    await pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c, features: _typing);
    c.inject('run.update', run());
    await tester.pump();
    expect(find.byKey(const ValueKey('run-wants-secret')), findsNothing, reason: 'it is not waiting yet');

    c.inject('run.update', run(wants: 'secret'));
    await tester.pump();
    expect(find.text('Waiting for a password'), findsOneWidget);
    await tester.tap(find.text('Enter password'));
    await settle(tester);
    final field = find.byKey(const ValueKey('run-secret-field'));
    final tf = tester.widget<TextField>(field);
    expect(tf.obscureText, isTrue);
    expect(tf.autocorrect, isFalse);
    expect(tf.enableSuggestions, isFalse);

    await tester.enterText(field, secret);
    await tester.tap(find.widgetWithText(FilledButton, 'Send'));
    await settle(tester);
    expect(c.sent('run.input').single, {'key': key, 'id': 'r1', 'text': secret, 'secret': true});
    expect(find.byKey(const ValueKey('run-secret-field')), findsNothing, reason: 'the sheet closes once the machine took it');
    // Nowhere else: not a draft, not a message, not on screen.
    expect(c.composerDrafts.values.any((d) => d.contains(secret)), isFalse);
    expect(c.sent('session.input'), isEmpty);
    expect(find.textContaining(secret), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a refusal is shown as the machine put it, and the field is empty again', (tester) async {
    final c = _RunClient()..refuse = 'The window is not asking for a hidden input; nothing was typed.';
    await pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c, features: _typing);
    c.inject('run.update', run(wants: 'secret'));
    await tester.pump();
    await tester.tap(find.text('Enter password'));
    await settle(tester);
    final field = find.byKey(const ValueKey('run-secret-field'));
    await tester.enterText(field, secret);
    await tester.tap(find.widgetWithText(FilledButton, 'Send'));
    await settle(tester);
    expect(find.byKey(const ValueKey('run-secret-error')), findsOneWidget);
    expect(find.textContaining('not asking for a hidden input'), findsOneWidget);
    expect(tester.widget<TextField>(field).controller!.text, isEmpty, reason: 'what was typed does not stay in the field');
    expect(c.sent('run.input'), hasLength(1), reason: 'sent once, not again by itself');
    await tester.tap(find.text('Cancel'));
    await settle(tester);
    await finish(tester, c);
  });

  testWidgets('the window of a running command takes text and keys', (tester) async {
    final c = _RunClient();
    await pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c, features: _typing);
    c.inject('run.update', run());
    await tester.pump();
    await tester.tap(find.text('Open window'));
    await tester.pump();
    await tester.pump();
    expect(find.byType(TerminalView), findsOneWidget);
    expect(find.byType(RunInputBar), findsOneWidget);
    expect(find.text('Type into the terminal'), findsNothing, reason: 'the session\'s own input row is not this window\'s');

    await tester.enterText(find.byKey(const ValueKey('run-input-field')), 'yes');
    await tester.tap(find.byKey(const ValueKey('run-input-send')));
    await tester.pump();
    expect(c.sent('run.input').single, {'key': key, 'id': 'r1', 'text': 'yes', 'enter': true});
    expect(c.sent('session.input'), isEmpty, reason: 'nothing goes to the agent');
    expect(tester.widget<TextField>(find.byKey(const ValueKey('run-input-field'))).controller!.text, isEmpty);
    expect(c.composerDrafts[key] ?? '', isEmpty, reason: 'no draft is kept for a command\'s window');

    // The key bar presses keys there, not in the session.
    await tester.tap(find.text('Enter').first);
    await tester.pump();
    expect(c.sent('run.keys').single, {'key': key, 'id': 'r1', 'keys': ['Enter']});
    expect(c.sent('session.keys'), isEmpty);

    // The password entry is one tap away here as well.
    await tester.tap(find.byKey(const ValueKey('run-secret-button')));
    await settle(tester);
    expect(find.byKey(const ValueKey('run-secret-field')), findsOneWidget);
    await tester.tap(find.text('Cancel'));
    await settle(tester);
    await finish(tester, c);
  });

  testWidgets('with a machine that cannot type into a window, it stays view-only', (tester) async {
    final c = _RunClient();
    await pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c);
    c.inject('run.update', run(wants: 'secret'));
    await tester.pump();
    expect(find.text('Waiting for a password'), findsOneWidget);
    expect(find.text('Enter password'), findsNothing);
    await tester.tap(find.text('Open window'));
    await tester.pump();
    await tester.pump();
    expect(find.byType(RunInputBar), findsNothing);
    await tester.tap(find.text('Enter').first);
    await tester.pump();
    expect(c.sent('run.keys'), isEmpty);
    expect(find.textContaining('view-only'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('a command that has ended asks for nothing', (tester) async {
    final c = _RunClient();
    await pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c, features: _typing);
    c.inject('run.update', run(state: 'done', wants: 'secret'));
    await tester.pump();
    expect(find.text('Waiting for a password'), findsNothing);
    await finish(tester, c);
  });
}
