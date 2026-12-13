import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/prefs.dart';
import 'package:porthole/widgets/event_tile.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fakes.dart';

const key = 'claude:cb1';

Map<String, dynamic> said(String text) => {'seq': 1, 'type': 'assistant.text', 'id': 'a1', 'text': text};

Future<FakeClient> pumpBlock(WidgetTester tester, String markdown, {String status = 'idle'}) {
  final c = FakeClient();
  c.transcripts[key] = [said(markdown)];
  return pumpSession(
    tester,
    key,
    sessions: [session(key, status: status)],
    client: c,
  );
}

IconButton button(WidgetTester tester, String k) => tester.widget<IconButton>(find.byKey(ValueKey(k)));

Future<void> settleSheet(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 500));
}

void main() {
  group('shell detection', () {
    const table = <(String, String, String?)>[
      ('sh', 'echo hi', 'echo hi'),
      ('bash', 'ls -la\n', 'ls -la'),
      ('zsh', 'print hi', 'print hi'),
      ('shell', 'whoami', 'whoami'),
      ('BASH', 'pwd', 'pwd'),
      ('dart', 'void main() {}', null),
      ('python', 'print(1)', null),
      ('', 'git status', 'git status'),
      ('', '\n  flutter test\n', 'flutter test'),
      ('', 'go test ./...', 'go test ./...'),
      ('', './build.sh --release', './build.sh --release'),
      ('', '~/bin/tool', '~/bin/tool'),
      ('', '/usr/bin/env', '/usr/bin/env'),
      ('', 'sudo systemctl restart porthole', 'sudo systemctl restart porthole'),
      ('', 'gopher := 1', null),
      ('', 'const x = 1;', null),
      ('', 'make', 'make'),
      ('', '', null),
      ('console', '\$ npm test\n> ok\n\$ npm run build', 'npm test\nnpm run build'),
      ('console', 'npm test', 'npm test'),
      // "! command" is how an agent says "run this yourself"; the mark is
      // not part of the command.
      ('', '! bash /tmp/claude-1000/x/check.sh', 'bash /tmp/claude-1000/x/check.sh'),
      ('bash', '! gcloud auth login', 'gcloud auth login'),
      ('', '! cd app\n! flutter test', 'cd app\nflutter test'),
      ('', '! anything at all', 'anything at all'),
      // A prompt marks a command in any shell block, and without a label.
      ('', '\$ wrangler deploy\nDeployed.', 'wrangler deploy'),
      ('sh', '\$ make\nok\n\$ make test', 'make\nmake test'),
      // Common first words.
      ('', 'bash scripts/verify-release/verify-release.sh v1.1.1 --only 418', 'bash scripts/verify-release/verify-release.sh v1.1.1 --only 418'),
      ('', 'gh pr view 12', 'gh pr view 12'),
      ('', 'ssh host uptime', 'ssh host uptime'),
      ('', 'export PATH=\$PATH:/x', 'export PATH=\$PATH:/x'),
      ('', 'echo done', 'echo done'),
      ('', 'sops -d site.yaml', 'sops -d site.yaml'),
      ('fish', 'set -x A 1', 'set -x A 1'),
      // NAME=value before a command.
      ('', 'SOPS_FILE=site.yaml ./put.sh KEY', 'SOPS_FILE=site.yaml ./put.sh KEY'),
      ('', 'CGO_ENABLED=0 GOOS=linux go build ./...', 'CGO_ENABLED=0 GOOS=linux go build ./...'),
      // Not commands.
      ('', 'NAME=value', null),
      ('', 'API_URL=https://example.com\nDEBUG=true', null),
      ('', 'NAME=John Smith', null),
      ('', 'find the file and open it', null),
      ('', 'time passes', null),
      ('', '!important', null),
      ('yaml', '! not shell', null),
    ];
    for (final (lang, code, want) in table) {
      test('"$lang" ${code.replaceAll('\n', r'\n')}', () => expect(shellCommand(lang, code), want));
    }
  });

  group('! eligibility', () {
    test('simple lines join with &&', () => expect(bangCommand('cd app\n\nflutter test'), 'cd app && flutter test'));
    test('one line passes through', () => expect(bangCommand('git status'), 'git status'));
    test('a continuation refuses', () => expect(bangCommand('docker run \\\n  -it alpine'), isNull));
    test('a heredoc refuses', () => expect(bangCommand('cat <<EOF > x\nhi\nEOF'), isNull));
    test('a comment line refuses', () => expect(bangCommand('# build it\nmake'), isNull));
  });

  group('wrapping', () {
    // One line a few times the width of the screen: wrapped, it still fits
    // on screen together with the block's buttons.
    final long = List.filled(12, 'cracked hashes are removed').join(' ');
    final block = '```markdown\n## 3.3.0\n\n$long\n```';

    Future<FakeClient> pumpWith(WidgetTester tester, ChatPrefs? prefs) {
      final c = FakeClient();
      c.transcripts[key] = [said(block)];
      return pumpSession(tester, key, sessions: [session(key, status: 'idle')], client: c, prefs: prefs);
    }

    testWidgets('a block wraps its lines, whatever its language', (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = ChatPrefs();
      await prefs.load();
      final c = await pumpWith(tester, prefs);
      expect(find.byKey(const ValueKey('code-wrapped')), findsOneWidget);
      expect(find.byKey(const ValueKey('code-sideways')), findsNothing);
      // The long line took several rows and none of it is off screen.
      final text = tester.getRect(find.descendant(of: find.byType(CodeBlockView), matching: find.byType(SelectableText)));
      expect(text.right, lessThanOrEqualTo(tester.getRect(find.byType(Scaffold)).right));
      final wrapped = text.height;

      // Sideways, the same text is one row for the long line and wider than
      // the screen.
      await prefs.setWrapCode(false);
      await tester.pump();
      final wide = tester.getRect(find.descendant(of: find.byType(CodeBlockView), matching: find.byType(SelectableText)));
      expect(wide.height, lessThan(wrapped));
      expect(wide.width, greaterThan(tester.getRect(find.byType(Scaffold)).width));
      await finish(tester, c);
    });

    testWidgets('the wrap button switches every block to sideways scrolling, and the choice is kept', (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = ChatPrefs();
      await prefs.load();
      final c = await pumpWith(tester, prefs);
      await tester.tap(find.byKey(const ValueKey('wrap-code')));
      await tester.pump();
      expect(find.byKey(const ValueKey('code-sideways')), findsOneWidget);
      expect(find.byKey(const ValueKey('code-wrapped')), findsNothing);
      expect((await SharedPreferences.getInstance()).getBool(ChatPrefs.wrapCodeKey), isFalse);

      // A later start of the app reads the choice back.
      final again = ChatPrefs();
      await again.load();
      expect(again.wrapCode, isFalse);

      await tester.tap(find.byKey(const ValueKey('wrap-code')));
      await tester.pump();
      expect(find.byKey(const ValueKey('code-wrapped')), findsOneWidget);
      expect((await SharedPreferences.getInstance()).getBool(ChatPrefs.wrapCodeKey), isTrue);
      await finish(tester, c);
    });

    testWidgets('without the preferences a block wraps and has no wrap button', (tester) async {
      final c = await pumpWith(tester, null);
      expect(find.byKey(const ValueKey('code-wrapped')), findsOneWidget);
      expect(find.byKey(const ValueKey('wrap-code')), findsNothing);
      await finish(tester, c);
    });
  });

  testWidgets('a non-shell block only has Copy', (tester) async {
    final c = await pumpBlock(tester, 'Here:\n\n```dart\nvoid main() {}\n```');
    expect(find.byKey(const ValueKey('copy-code')), findsOneWidget);
    expect(find.byKey(const ValueKey('run-bang')), findsNothing);
    expect(find.byKey(const ValueKey('run-window')), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a shell block has Copy and both run actions', (tester) async {
    final c = await pumpBlock(tester, 'Run:\n\n```sh\ngo test ./...\n```');
    expect(find.byKey(const ValueKey('copy-code')), findsOneWidget);
    expect(button(tester, 'run-bang').onPressed, isNotNull);
    expect(button(tester, 'run-window').onPressed, isNotNull);
    await finish(tester, c);
  });

  testWidgets('Run with ! is disabled while the session is busy', (tester) async {
    final c = await pumpBlock(tester, '```bash\nmake\n```', status: 'busy');
    expect(button(tester, 'run-bang').onPressed, isNull);
    expect(find.byTooltip('The session is busy; use Run in a window'), findsOneWidget);
    expect(button(tester, 'run-window').onPressed, isNotNull);
    await finish(tester, c);
  });

  testWidgets('a multi-line block offers only the window', (tester) async {
    final c = await pumpBlock(tester, '```bash\ncat <<EOF > notes\nhi\nEOF\n```');
    expect(find.byKey(const ValueKey('run-bang')), findsNothing);
    expect(find.byTooltip('multi-line: run in a window'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('Run with ! confirms, then types !command into the session', (tester) async {
    final c = await pumpBlock(tester, '```sh\ncd app\nflutter test\n```');
    await tester.tap(find.byKey(const ValueKey('run-bang')));
    await settleSheet(tester);
    expect(find.text('!cd app && flutter test'), findsOneWidget);
    expect(find.textContaining('Typed into the session as'), findsOneWidget);
    expect(find.text('Send output to the session'), findsNothing);
    await tester.tap(find.text('Cancel'));
    await settleSheet(tester);
    expect(c.sent('session.input'), isEmpty);
    await tester.tap(find.byKey(const ValueKey('run-bang')));
    await settleSheet(tester);
    await tester.tap(find.byKey(const ValueKey('run-sheet-run')));
    await settleSheet(tester);
    final sent = c.sent('session.input').single;
    expect(sent['text'], '!cd app && flutter test');
    expect(sent['enter'], true);
    expect(sent['key'], key);
    await finish(tester, c);
  });

  // As an agent writes it: unlabelled blocks, one with the "!" that tells
  // the person to run it themselves.
  testWidgets('commands an agent asks the person to run can be run from the chat', (tester) async {
    final c = await pumpBlock(tester, 'Run this:\n\n```\n! bash /tmp/claude-1000/x/check.sh\n```\n\nand then:\n\n```\nbash scripts/verify-release.sh v1.1.1 --only 418\n```');
    expect(find.byKey(const ValueKey('run-bang')), findsNWidgets(2));
    expect(find.byKey(const ValueKey('run-window')), findsNWidgets(2));
    await tester.tap(find.byKey(const ValueKey('run-bang')).first);
    await settleSheet(tester);
    // One "!", the app's own: the block's mark is not typed twice.
    expect(find.text('!bash /tmp/claude-1000/x/check.sh'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('run-sheet-run')));
    await settleSheet(tester);
    expect(c.sent('session.input').single['text'], '!bash /tmp/claude-1000/x/check.sh');
    await finish(tester, c);
  });

  // An agent started in a plain terminal: nothing can be typed into it,
  // but a command can still run in a window of its own.
  testWidgets('a session outside tmux offers Run in a window when the daemon can do it', (tester) async {
    Future<FakeClient> open(Map<String, dynamic> features) async {
      final c = FakeClient();
      c.transcripts[key] = [said('Run:\n\n```sh\nmake test\n```')];
      c.inject('hello', {'name': 'desk', 'version': '1', 'features': features, 'sessions': [{...session(key, status: 'busy'), 'controllable': false, 'pane_id': '', 'tmux_session': ''}]});
      await tester.pumpWidget(MaterialApp(home: buildSession(c, key)));
      await tester.pump();
      await tester.pump();
      return c;
    }

    var c = await open(const {});
    expect(find.byKey(const ValueKey('copy-code')), findsOneWidget);
    expect(find.byKey(const ValueKey('run-window')), findsNothing, reason: 'an older daemon refuses it');
    await finish(tester, c);

    c = await open(const {'run_detached': true});
    expect(find.byKey(const ValueKey('run-window')), findsOneWidget);
    // Run with ! is there to say why it cannot be used.
    await tester.tap(find.byKey(const ValueKey('run-bang')));
    await tester.pump();
    expect(find.textContaining('its agent is not running in tmux'), findsOneWidget);
    expect(c.sent('session.input'), isEmpty);
    await tester.tap(find.byKey(const ValueKey('run-window')));
    await settleSheet(tester);
    expect(find.textContaining('in a tmux window of its own'), findsOneWidget);
    expect(find.byKey(const ValueKey('run-sheet-feed')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('run-sheet-run')));
    await settleSheet(tester);
    expect(c.sent('session.run').single, {'key': key, 'command': 'make test', 'feed': false});
    await finish(tester, c);
  });

  testWidgets('Run in a window sends session.run with the feed switch', (tester) async {
    final c = await pumpBlock(tester, '```console\n\$ npm test\n```', status: 'busy');
    await tester.tap(find.byKey(const ValueKey('run-window')));
    await settleSheet(tester);
    expect(find.textContaining('Runs in a tmux window'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('run-sheet-run')));
    await settleSheet(tester);
    expect(c.sent('session.run').single, {'key': key, 'command': 'npm test', 'feed': true});
    await tester.tap(find.byKey(const ValueKey('run-window')));
    await settleSheet(tester);
    await tester.tap(find.byKey(const ValueKey('run-sheet-feed')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('run-sheet-run')));
    await settleSheet(tester);
    expect(c.sent('session.run').last['feed'], false);
    await finish(tester, c);
  });
}
