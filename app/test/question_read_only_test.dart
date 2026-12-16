import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/main.dart';
import 'package:porthole/models.dart';
import 'package:porthole/screens/question_flow.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fakes.dart';

const key = 'claude:a';

/// A session whose agent runs outside any terminal the machine types into,
/// waiting on a question. [mark] is what the daemon says about the question;
/// left out, the daemon is one from before it said anything.
Map<String, dynamic> outside({bool? mark, bool two = false, String? preview}) => {
      ...session(key, status: 'waiting_input', pane: '', tmux: '', question: {...questionJson(two: two, preview: preview), 'read_only': ?mark}),
      'controllable': false,
    };

Finder get selectable => find.byWidgetPredicate((w) => w is RadioListTile || w is CheckboxListTile || w is Radio || w is Checkbox || w is TextField);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  test('a question is read-only when the daemon says so, and by the session when it says nothing', () {
    Session mk(Map<String, dynamic> j) => Session.fromJson(j);
    expect(mk(outside(mark: true)).questionReadOnly, isTrue);
    // The daemon's word wins over where the session runs: it may have
    // another way to deliver the answer.
    expect(mk(outside(mark: false)).questionReadOnly, isFalse);
    expect(mk({...session(key, status: 'waiting_input', question: {...questionJson(), 'read_only': true})}).questionReadOnly, isTrue);
    // A daemon from before the mark.
    expect(mk(outside()).questionReadOnly, isTrue);
    expect(mk(session(key, status: 'waiting_input', question: questionJson())).questionReadOnly, isFalse);
    expect(mk(session(key, status: 'waiting_input')).questionReadOnly, isFalse, reason: 'no question');
  });

  testWidgets('the session list says the question waits at the machine', (tester) async {
    late BuildContext ctx;
    await tester.pumpWidget(MaterialApp(home: Builder(builder: (c) {
      ctx = c;
      return const SizedBox();
    })));
    final st = sessionState(ctx, Session.fromJson(outside(mark: true)));
    expect(st.label, 'question at the machine');
    expect(st.attention, isTrue);
    expect(sessionStateLabel(ctx, Session.fromJson(outside(mark: true))), 'question at the machine · read-only');
    expect(sessionState(ctx, Session.fromJson(session(key, status: 'waiting_input', question: questionJson()))).label, 'needs your answer');
  });

  testWidgets('a read-only question offers View, not Answer, under the reason, and opens for reading only', (tester) async {
    final c = await pumpSession(tester, key, sessions: [outside(mark: true, two: true)]);
    expect(find.text('Claude is asking 2 questions. Answer at the machine.'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, 'View'), findsOneWidget);
    expect(find.text('Answer'), findsNothing);
    expect(find.text('Answer (draft saved)'), findsNothing);
    // The reason comes first on the screen.
    final banner = tester.getTopLeft(find.textContaining('so it is read-only here'));
    final strip = tester.getTopLeft(find.text('Claude is asking 2 questions. Answer at the machine.'));
    expect(banner.dy, lessThan(strip.dy));

    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    expect(find.byType(QuestionViewScreen), findsOneWidget);
    expect(find.byType(QuestionFlowScreen), findsNothing);
    expect(find.byKey(const ValueKey('question-read-only')), findsOneWidget);
    expect(find.text('Read-only. This session is not running in tmux, so these questions have to be answered at the machine.'), findsOneWidget);
    // Every question and option is there to read, on one page.
    expect(find.text('2 questions'), findsOneWidget);
    expect(find.text('Which transport should the relay use?'), findsOneWidget);
    expect(find.text('WebSocket'), findsOneWidget);
    expect(find.text('One can be chosen'), findsWidgets);
    // Nothing to choose, type or send.
    expect(selectable, findsNothing);
    expect(find.text('Submit'), findsNothing);
    expect(find.text('Next'), findsNothing);
    await tester.tap(find.text('WebSocket'));
    await tester.pump();
    expect(c.sent('question.answer'), isEmpty);
    expect(c.questionDrafts, isEmpty);
    await finish(tester, c);
  });

  testWidgets('one read-only question reads in the singular and shows a preview as text', (tester) async {
    final c = await pumpSession(tester, key, sessions: [outside(mark: true, preview: 'ws://relay.example\nline two')]);
    expect(find.text('Claude is asking a question. Answer at the machine.'), findsOneWidget);
    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    expect(find.text('Question'), findsOneWidget);
    expect(find.text('Read-only. This session is not running in tmux, so this question has to be answered at the machine.'), findsOneWidget);
    expect(find.text('ws://relay.example\nline two'), findsOneWidget);
    expect(find.text('Show more'), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a daemon that does not mark questions still gets the read-only view for a session outside a terminal', (tester) async {
    final c = await pumpSession(tester, key, sessions: [outside()]);
    expect(find.widgetWithText(OutlinedButton, 'View'), findsOneWidget);
    expect(find.text('Answer'), findsNothing);
    await finish(tester, c);
  });

  testWidgets('the view closes with a notice when the question is answered at the machine', (tester) async {
    final c = await pumpSession(tester, key, sessions: [outside(mark: true)]);
    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    c.inject('session.upsert', {...session(key, pane: '', tmux: ''), 'controllable': false});
    // The session works again and its state ring never settles.
    for (var i = 0; i < 12; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(find.byType(QuestionViewScreen), findsNothing);
    expect(find.text(questionGoneAtMachineNotice), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('the view closes when the session becomes answerable, and the strip then offers Answer', (tester) async {
    final c = await pumpSession(tester, key, sessions: [outside(mark: true)]);
    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    c.inject('session.upsert', session(key, status: 'waiting_input', question: {...questionJson(), 'read_only': false}));
    await tester.pumpAndSettle();
    expect(find.byType(QuestionViewScreen), findsNothing);
    expect(find.text(questionGoneAtMachineNotice), findsNothing);
    expect(find.widgetWithText(FilledButton, 'Answer'), findsOneWidget);
    await finish(tester, c);
  });
}
