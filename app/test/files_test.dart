import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:porthole/demo/fixture.dart' as fx;
import 'package:porthole/files.dart';
import 'package:porthole/screens/new_session.dart';
import 'package:porthole/widgets/composer.dart';
import 'package:porthole/widgets/event_tile.dart';
import 'package:porthole/widgets/files.dart';
import 'package:porthole/widgets/images.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fakes.dart';

const key = 'claude:f1';
const http = {'files_http': true};

Map<String, dynamic> ev(int seq, String type, String text) => {'seq': seq, 'type': type, 'ts': DateTime.now().toUtc().toIso8601String(), 'text': text};

LocalFile local(String name, List<int> bytes, {bool thumb = false}) => LocalFile(name: name, size: bytes.length, open: () => Stream.value(bytes), thumb: thumb ? bytes : null);

/// A session screen over a daemon with the HTTP file routes.
Future<FakeClient> pumpFiles(WidgetTester tester, List<Map<String, dynamic>> events, {FakeClient? client, Map<String, dynamic> features = http}) async {
  final c = client ?? FakeClient();
  c.transcripts[key] = events;
  await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')], features: features);
  await tester.pump();
  await tester.pump();
  return c;
}

/// Taps a link in a rendered reply. Links are spans inside the text, not
/// widgets of their own, so the span's own tap handler is called.
void tapLink(WidgetTester tester, String label) {
  bool visit(InlineSpan span) {
    if (span is TappableTextSpan && span.onTap != null && span.toPlainText() == label) {
      span.onTap!();
      return true;
    }
    return span is TextSpan && (span.children ?? const <InlineSpan>[]).any(visit);
  }

  for (final rt in tester.widgetList<RichText>(find.byWidgetPredicate((w) => w is RichText))) {
    if (visit(rt.text)) return;
  }
  fail('no link "$label" on screen');
}

void main() {
  final opened = <String>[];
  final links = <Uri>[];
  setUp(() {
    opened.clear();
    links.clear();
    openWithSystem = (f) async {
      opened.add(f.path);
      return null;
    };
    openWebLink = (u) async {
      links.add(u);
      return true;
    };
  });

  group('paths', () {
    test('the kind of a file follows its extension', () {
      expect(fileKind('/a/b/clip.MP4'), FileKind.video);
      expect(fileKind('~/x/brief.pdf'), FileKind.pdf);
      expect(fileKind('notes.md'), FileKind.text);
      expect(fileKind('/a/page.html'), FileKind.web);
      expect(fileKind('/a/song.m4a'), FileKind.audio);
      expect(fileKind('/a/key.pem'), FileKind.other);
      expect(fileKind('/a/noext'), FileKind.other);
      expect(fileName('/a/b/clip.mp4'), 'clip.mp4');
      expect(fileExtension('/a/.env'), '');
      expect(isServedPath('/a/b/clip.mp4'), isTrue);
      expect(isServedPath('out/clip.mp4'), isTrue);
      expect(isServedPath('/a/.hidden.mp4'), isFalse);
      expect(isServedPath('/a/b/run.sh'), isFalse);
      expect(isServedPath('https://x.io/a.mp4'), isFalse);
    });

    test('files a reply names by path are found in prose and inline code', () {
      const text = 'Rendered `/home/u/Videos/ad-01.mp4` and ~/out/brief.pdf.\n'
          'Notes are in /tmp/run/notes.md, the shot in /tmp/run/shot.png.\n\n'
          '[the plan](/home/u/plan.md) and ![x](/tmp/y.mp4)\n\n'
          '```\n/tmp/in-a-block.mp4\n```\n'
          'not rel/e.mp4, https://x.io/f.mp4, /tmp/.hidden.mp4, /tmp/run.sh or /home/u/Videos/ad-01.mp4 again';
      expect(bareFilePaths(text), ['/home/u/Videos/ad-01.mp4', '~/out/brief.pdf', '/tmp/run/notes.md']);
      // Images keep their own path: the two lists do not overlap.
      expect(bareImagePaths(text), ['/tmp/run/shot.png']);
      expect(bareFilePaths('a /x/1.mp4 /x/2.mp4 /x/3.mp4', max: 2), ['/x/1.mp4', '/x/2.mp4']);
    });

    test('attachments are written as lines and read back from a message', () {
      expect(attachedLine('/up/a.png'), 'Attached image: /up/a.png');
      expect(attachedLine('/up/a.pdf'), 'Attached file: /up/a.pdf');
      expect(attachedLine('/up/a.heic'), 'Attached file: /up/a.heic');
      expect(withAttachments(' look ', ['/up/a.png', '/up/b.mov']), 'look\n\nAttached image: /up/a.png\nAttached file: /up/b.mov');
      expect(withAttachments('', ['/up/b.mov']), 'Attached file: /up/b.mov');
      expect(withAttachments('just text', const []), 'just text');

      final parts = splitAttachments('look\n\nAttached image: /up/a.png\nAttached file: /up/b c.mov\nAttached file: rel.pdf\nsaid Attached file: /x.pdf');
      expect(parts.text, 'look\n\nAttached file: rel.pdf\nsaid Attached file: /x.pdf');
      expect(parts.images, ['/up/a.png']);
      expect(parts.files, ['/up/b c.mov']);
      expect(splitAttachments('plain').files, isEmpty);
    });
  });

  group('viewing', () {
    testWidgets('a file named by path gets a tile: size, download, then the system opens it', (tester) async {
      final c = FakeClient()..remoteFiles['/home/u/Videos/ad-01.mp4'] = List.filled(2 * 1024 * 1024, 7);
      await pumpFiles(tester, [ev(1, 'assistant.text', 'Rendered `/home/u/Videos/ad-01.mp4` for you, and /home/u/gone.mp4 too.')], client: c);
      // The one the machine serves has a tile; the other only its text.
      expect(find.byType(FileTile), findsNWidgets(2));
      expect(find.text('ad-01.mp4'), findsOneWidget);
      expect(find.text('2.0 MB · Video'), findsOneWidget);
      expect(find.text('gone.mp4'), findsNothing);
      expect(c.statted, ['/home/u/Videos/ad-01.mp4', '/home/u/gone.mp4']);
      expect(c.fetched, isEmpty, reason: 'nothing is downloaded until asked');

      await tester.tap(find.byKey(const ValueKey('file-download')));
      await tester.pump();
      await tester.pump();
      expect(c.fetched, ['/home/u/Videos/ad-01.mp4']);
      expect(opened.single, endsWith('ad-01.mp4'));
      expect(File(opened.single).lengthSync(), 2 * 1024 * 1024);
      // Once downloaded it opens again without another transfer.
      await tester.tap(find.byKey(const ValueKey('file-open')));
      await tester.pump();
      expect(opened, hasLength(2));
      expect(c.fetched, hasLength(1));
      await finish(tester, c);
    });

    testWidgets('a text file opens inside the app, Markdown rendered', (tester) async {
      final c = FakeClient()..remoteFiles['/home/u/plan.md'] = utf8.encode('# The plan\n\nShip it.');
      await pumpFiles(tester, [ev(1, 'assistant.text', 'I wrote the plan to /home/u/plan.md')], client: c);
      expect(find.textContaining('· Text'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('file-download')));
      await tester.pumpAndSettle();
      expect(find.byType(TextFileViewer), findsOneWidget);
      expect(find.text('Ship it.'), findsOneWidget);
      expect(opened, isEmpty);
      // It can still be handed to another app.
      await tester.tap(find.byTooltip('Open in another app'));
      await tester.pump();
      expect(opened.single, endsWith('plan.md'));
      await tester.pageBack();
      await tester.pumpAndSettle();
      await finish(tester, c);
    });

    testWidgets('a failed download says why on the tile and can be tried again', (tester) async {
      final c = FakeClient()..remoteFiles['/v/a.mov'] = [1, 2, 3];
      await pumpFiles(tester, [ev(1, 'assistant.text', 'See /v/a.mov')], client: c);
      final content = c.remoteFiles.remove('/v/a.mov')!;
      await tester.tap(find.byKey(const ValueKey('file-download')));
      await tester.pump();
      await tester.pump();
      expect(find.text('Not available on the machine'), findsOneWidget);
      expect(opened, isEmpty);
      c.remoteFiles['/v/a.mov'] = content;
      await tester.tap(find.byTooltip('Try again'));
      await tester.pump();
      await tester.pump();
      expect(opened, hasLength(1));
      await finish(tester, c);
    });

    testWidgets('a daemon without the routes gets no tiles', (tester) async {
      final c = FakeClient()..remoteFiles['/v/a.mov'] = [1];
      await pumpFiles(tester, [ev(1, 'assistant.text', 'See /v/a.mov')], client: c, features: const {});
      expect(find.byType(FileTile), findsNothing);
      expect(c.statted, isEmpty);
      await finish(tester, c);
    });

    testWidgets('a web link opens in the browser; a link to a file opens the file', (tester) async {
      final c = FakeClient()..remoteFiles['docs/guide.md'] = utf8.encode('# Guide');
      await pumpFiles(tester, [ev(1, 'assistant.text', 'Read [the docs](https://example.com/docs) or [the guide](docs/guide.md:12).')], client: c);
      expect(find.byType(FileTile), findsNothing, reason: 'a link is not a tile until tapped');
      tapLink(tester, 'the docs');
      await tester.pump();
      expect(links.single.toString(), 'https://example.com/docs');

      tapLink(tester, 'the guide');
      await tester.pumpAndSettle();
      // The line number is dropped: the file is what the machine serves.
      expect(c.statted, ['docs/guide.md']);
      expect(find.byType(FileTile), findsOneWidget);
      expect(find.text('guide.md'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('file-download')));
      await tester.pumpAndSettle();
      expect(find.byType(TextFileViewer), findsOneWidget);
      await tester.pageBack();
      await tester.pumpAndSettle();
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();
      await finish(tester, c);
    });

    testWidgets('a link to something the machine does not serve says so', (tester) async {
      final c = await pumpFiles(tester, [ev(1, 'assistant.text', 'See [the script](scripts/run.sh).')]);
      tapLink(tester, 'the script');
      await tester.pump();
      expect(find.text('Cannot open scripts/run.sh from here'), findsOneWidget);
      expect(c.statted, isEmpty);
      await finish(tester, c);
    });
  });

  group('attaching', () {
    final png = fx.demoPng(width: 4, height: 4);

    testWidgets('several files of any kind go up over HTTP and the message names each', (tester) async {
      final c = FakeClient();
      c.files['/state/uploads/sess/shot.png'] = ('image/png', png);
      c.remoteFiles['/state/uploads/sess/brief.pdf'] = [1, 2, 3, 4];
      await pumpFiles(tester, const [], client: c);
      expect(find.byTooltip('Attach files'), findsOneWidget);
      final state = tester.state<ComposerState>(find.byType(Composer).first);
      state.attachForTest(local('shot.png', png, thumb: true));
      state.attachForTest(local('brief.pdf', [1, 2, 3, 4]));
      await tester.pump();
      expect(find.byKey(const ValueKey('pending-image')), findsNWidgets(2));
      expect(find.textContaining('brief.pdf · 4 B'), findsOneWidget);
      await tester.enterText(find.byType(TextField), 'review these');

      // A refusal keeps the draft and both files.
      c.failUpload = 'File larger than 250 MB';
      await tester.tap(find.byIcon(Icons.send));
      await tester.pump();
      await tester.pump();
      expect(find.text('Image not sent: File larger than 250 MB'), findsOneWidget);
      expect(c.sent('session.input'), isEmpty);
      expect(state.pendingFiles, hasLength(2));

      c.failUpload = null;
      await tester.tap(find.byIcon(Icons.send));
      for (var i = 0; i < 5; i++) {
        await tester.pump();
      }
      expect([for (final u in c.uploads) (u.name, u.key)], [('shot.png', key), ('brief.pdf', key)]);
      expect(c.uploads.last.bytes, [1, 2, 3, 4]);
      expect(c.uploads.first.clientId, isNotEmpty);
      expect(c.sent('file.put'), isEmpty);
      expect(c.sent('session.input').single['text'], 'review these\n\nAttached image: /state/uploads/sess/shot.png\nAttached file: /state/uploads/sess/brief.pdf');
      expect(state.pendingFiles, isEmpty);

      // The pending bubble shows the picture and names the file.
      final bubble = find.byType(PendingBubble);
      expect(find.descendant(of: bubble, matching: find.byType(Image)), findsOneWidget);
      expect(find.descendant(of: bubble, matching: find.text('brief.pdf')), findsOneWidget);
      expect(find.textContaining('Attached file:'), findsNothing);
      await finish(tester, c);
    });

    testWidgets('a sent message shows its attached file as a tile', (tester) async {
      final c = FakeClient()..remoteFiles['/state/uploads/sess/brief.pdf'] = List.filled(1500, 1);
      await pumpFiles(tester, [ev(1, 'user', 'review this\n\nAttached file: /state/uploads/sess/brief.pdf\nAttached file: /state/uploads/sess/pruned.pdf')], client: c);
      expect(find.text('review this'), findsOneWidget);
      expect(find.text('brief.pdf'), findsOneWidget);
      expect(find.text('1 KB · PDF'), findsOneWidget);
      // One that is gone still has a tile, saying so.
      expect(find.text('pruned.pdf'), findsOneWidget);
      expect(find.text('Not available on the machine'), findsOneWidget);
      expect(find.textContaining('Attached file:'), findsNothing);
      await finish(tester, c);
    });

    testWidgets('an older daemon takes one image and nothing else', (tester) async {
      final c = await pumpFiles(tester, const [], features: const {});
      expect(find.byTooltip('Attach an image'), findsOneWidget);
      final state = tester.state<ComposerState>(find.byType(Composer).first);
      state.attachForTest(local('brief.pdf', [1, 2, 3, 4]));
      await tester.pump();
      await tester.tap(find.byIcon(Icons.send));
      await tester.pump();
      await tester.pump();
      expect(find.textContaining('takes PNG, JPEG, WebP and GIF images only'), findsOneWidget);
      expect(c.uploads, isEmpty);
      expect(c.sent('session.input'), isEmpty);
      await finish(tester, c);
    });
  });

  group('new session', () {
    Future<_SpawnClient> open(WidgetTester tester, {Map<String, dynamic> features = http}) async {
      SharedPreferences.setMockInitialValues({});
      final c = _SpawnClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'features': {'claude': true, ...features}});
      await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: NewSessionScreen(client: c)));
      await tester.pump();
      await tester.pump();
      return c;
    }

    testWidgets('files are uploaded first, then the session starts with their paths', (tester) async {
      final c = await open(tester);
      expect(find.text('Attach files'), findsOneWidget);
      final state = tester.state<NewSessionScreenState>(find.byType(NewSessionScreen));
      state.attachForTest(local('brief.pdf', [1, 2, 3]));
      state.attachForTest(local('clip.mov', List.filled(3000, 2)));
      await tester.pump();
      expect(find.text('brief.pdf · 3 B'), findsOneWidget);
      expect(find.text('Attach more'), findsOneWidget);
      // One can be taken off again.
      tester.widget<InputChip>(find.byKey(const ValueKey('new-file-brief.pdf'))).onDeleted!();
      await tester.pump();
      expect(find.text('brief.pdf · 3 B'), findsNothing);
      state.attachForTest(local('notes.md', [9]));
      await tester.pump();

      await tester.enterText(find.byType(TextField).last, 'cut this down');
      await tester.ensureVisible(find.text('Start in tmux'));
      await tester.pump(const Duration(milliseconds: 400));
      await tester.tap(find.text('Start in tmux'));
      for (var i = 0; i < 6; i++) {
        await tester.pump();
      }
      // No session yet when they go up: no key.
      expect([for (final u in c.uploads) (u.name, u.key)], [('clip.mov', null), ('notes.md', null)]);
      expect(c.sent('session.spawn').single, {
        'provider': 'claude',
        'dir': '/work/porthole',
        'prompt': 'cut this down',
        'attachments': ['/state/uploads/new-1/clip.mov', '/state/uploads/new-1/notes.md'],
      });
      c.close();
    });

    testWidgets('a failed upload starts nothing and keeps the files', (tester) async {
      final c = await open(tester);
      final state = tester.state<NewSessionScreenState>(find.byType(NewSessionScreen));
      state.attachForTest(local('clip.mov', [1, 2]));
      await tester.pump();
      c.failUpload = 'File larger than 250 MB';
      await tester.ensureVisible(find.text('Start in tmux'));
      await tester.pump(const Duration(milliseconds: 400));
      await tester.tap(find.text('Start in tmux'));
      for (var i = 0; i < 4; i++) {
        await tester.pump();
      }
      expect(find.text('File larger than 250 MB'), findsOneWidget);
      expect(c.sent('session.spawn'), isEmpty);
      expect(find.text('clip.mov · 2 B'), findsOneWidget);
      expect(find.text('Start in tmux'), findsOneWidget);
      c.close();
    });

    testWidgets('an older daemon offers no attachments there', (tester) async {
      final c = await open(tester, features: const {});
      expect(find.byKey(const ValueKey('new-attach')), findsNothing);
      c.close();
    });
  });
}

/// A client that also answers repos.list and session.spawn.
class _SpawnClient extends FakeClient {
  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    if (type == 'repos.list') {
      requests.add((type, payload ?? const {}));
      return {
        'ok': true,
        'data': [
          {'name': 'porthole', 'path': '/work/porthole', 'source': 'repo', 'branch': 'main', 'last_provider': ''},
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
