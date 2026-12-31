import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/widgets/composer.dart';
import 'package:porthole/widgets/run_card.dart';

import 'fakes.dart';

const key = 'claude:kb1';

TextCapitalization capsOf(WidgetTester tester, Finder field) => tester.widget<TextField>(field).textCapitalization;

void main() {
  // Without it iOS starts every sentence in lower case: a field that asks
  // for nothing gets no capitals at all.
  testWidgets('the chat box asks the keyboard for sentence capitals, and what goes into a terminal is left as typed', (tester) async {
    final c = await pumpSession(tester, key, sessions: [session(key, status: 'idle')], features: const {'run_input': true});
    final chat = find.descendant(of: find.byType(Composer), matching: find.byType(TextField));
    expect(find.text('Message Claude'), findsOneWidget);
    expect(capsOf(tester, chat), TextCapitalization.sentences);
    expect(tester.widget<TextField>(chat).autocorrect, isNot(false), reason: 'the keyboard\'s corrections stay on, as in any message field');

    // The row under the terminal view types into a terminal: a "y", a
    // command or a password must arrive as typed.
    await tester.tap(find.byTooltip('Terminal view'));
    await tester.pump();
    await tester.pump();
    expect(find.text('Type into the terminal'), findsOneWidget);
    expect(capsOf(tester, find.descendant(of: find.byType(Composer), matching: find.byType(TextField))), TextCapitalization.none);
    await finish(tester, c);
  });

  testWidgets('a command\'s window and its password entry are left as typed', (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: Builder(builder: (context) {
        return Column(children: [
          RunInputBar(onSend: (_) async {}, onSecret: () => showRunSecretSheet(context, command: 'sudo -v', send: (_) async => null)),
        ]);
      })),
    ));
    expect(capsOf(tester, find.byKey(const ValueKey('run-input-field'))), TextCapitalization.none);
    await tester.tap(find.byKey(const ValueKey('run-secret-button')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(capsOf(tester, find.byKey(const ValueKey('run-secret-field'))), TextCapitalization.none);
  });
}
