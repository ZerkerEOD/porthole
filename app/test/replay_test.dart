import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'fakes.dart';

const key = 'claude:rp1';

Map<String, dynamic> ev(int seq, String type, String text) => {
  'seq': seq,
  'type': type,
  'ts': DateTime.now().toUtc().toIso8601String(),
  'id': 'e$seq',
  'text': text,
};

/// A reconnect as the app sees it: a new hello, after which the client
/// subscribes again.
Future<void> reconnect(WidgetTester tester, FakeClient c) async {
  c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [session(key, status: 'idle')]});
  await tester.pump();
  await tester.pump();
  await tester.pump();
}

/// A client whose history.page waits for [hold].
class SlowHistoryClient extends FakeClient {
  Completer<void>? hold;
  List<Map<String, dynamic>> older = [];
  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    if (type == 'session.subscribe' && payload?['after'] == null) {
      requests.add((type, payload ?? const {}));
      await null;
      return {'ok': true, 'data': {'epoch': epoch, 'events': transcripts[payload?['key']] ?? const [], 'has_more': true}};
    }
    if (type == 'history.page') {
      requests.add((type, payload ?? const {}));
      await hold?.future;
      return {'ok': true, 'data': {'epoch': epoch, 'events': older, 'has_more': false}};
    }
    return super.request(type, payload);
  }
}

void main() {
  // The daemon used to number events from 0, and the chat's check for
  // events it already had made an exception for 0: a replayed page that
  // held the first event was appended again in full. A chat of 150 events
  // or fewer repeated itself on every reconnect.
  for (final first in [0, 1]) {
    testWidgets('reconnects to a short chat numbered from $first repeat nothing', (tester) async {
      final c = FakeClient();
      c.transcripts[key] = [
        ev(first, 'user', 'How do I pick a model?'),
        ev(first + 1, 'assistant.text', 'Here is what the code does today.'),
        ev(first + 2, 'user', 'And attachments?'),
        ev(first + 3, 'assistant.text', 'One image at a time.'),
      ];
      await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);
      for (var i = 0; i < 3; i++) {
        await reconnect(tester, c);
      }
      expect(c.sent('session.subscribe').length, 4, reason: 'the open and three reconnects');
      for (final text in ['How do I pick a model?', 'Here is what the code does today.', 'And attachments?', 'One image at a time.']) {
        expect(find.text(text), findsOneWidget);
      }
      // And in order.
      final ys = [for (final t in ['How do I pick a model?', 'Here is what the code does today.', 'And attachments?', 'One image at a time.']) tester.getTopLeft(find.text(t)).dy];
      expect(ys, [...ys]..sort());
      await finish(tester, c);
    });
  }

  testWidgets('a reconnect asks for what was missed and adds it once', (tester) async {
    final c = FakeClient()..epoch = 'run1.0';
    c.transcripts[key] = [ev(1, 'user', 'first'), ev(2, 'assistant.text', 'second'), ev(3, 'assistant.text', 'third')];
    await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);
    // A live event moves the cursor too.
    c.transcripts[key]!.add(ev(4, 'assistant.text', 'fourth'));
    c.inject('event', {'key': key, 'epoch': 'run1.0', 'events': [c.transcripts[key]!.last]});
    await tester.pump();
    await tester.pump();
    expect(find.text('fourth'), findsOneWidget);

    c.transcripts[key]!.addAll([ev(5, 'user', 'fifth'), ev(6, 'assistant.text', 'sixth')]);
    await reconnect(tester, c);
    final again = c.sent('session.subscribe').last;
    expect(again['after'], 4);
    expect(again['epoch'], 'run1.0');
    for (final text in ['first', 'second', 'third', 'fourth', 'fifth', 'sixth']) {
      expect(find.text(text), findsOneWidget);
    }
    await finish(tester, c);
  });

  testWidgets('a daemon that restarted has its transcript shown afresh', (tester) async {
    final c = FakeClient()..epoch = 'run1.0';
    c.transcripts[key] = [ev(1, 'user', 'before one'), ev(2, 'assistant.text', 'before two'), ev(3, 'assistant.text', 'before three')];
    await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);
    expect(find.text('before three'), findsOneWidget);

    // Another run numbers the transcript on its own terms.
    c.epoch = 'run2.0';
    c.transcripts[key] = [ev(1, 'user', 'after one'), ev(2, 'assistant.text', 'after two')];
    await reconnect(tester, c);
    expect(c.sent('session.subscribe').last['epoch'], 'run1.0', reason: 'it asked to continue; the daemon said reset');
    expect(find.text('after one'), findsOneWidget);
    expect(find.text('after two'), findsOneWidget);
    expect(find.textContaining('before'), findsNothing);
    await finish(tester, c);
  });

  testWidgets('a push numbered under another epoch loads the chat again', (tester) async {
    final c = FakeClient()..epoch = 'run1.0';
    c.transcripts[key] = [ev(1, 'user', 'old one'), ev(2, 'assistant.text', 'old two')];
    await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);

    // The transcript file started over: the daemon announces the new epoch
    // with an empty batch.
    c.epoch = 'run1.1';
    c.transcripts[key] = [ev(1, 'user', 'new one')];
    final before = c.sent('session.subscribe').length;
    c.inject('event', {'key': key, 'epoch': 'run1.1', 'events': const []});
    await tester.pump();
    await tester.pump();
    await tester.pump();
    expect(c.sent('session.subscribe').length, before + 1);
    expect(c.sent('session.subscribe').last.containsKey('after'), isFalse);
    expect(find.text('new one'), findsOneWidget);
    expect(find.textContaining('old'), findsNothing);

    // Events of the new epoch follow on as usual.
    c.inject('event', {'key': key, 'epoch': 'run1.1', 'events': [ev(2, 'assistant.text', 'new two')]});
    await tester.pump();
    await tester.pump();
    expect(find.text('new two'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('a daemon upgraded from before epochs is treated as a restart', (tester) async {
    final c = FakeClient(); // no epoch: numbers from 0
    c.transcripts[key] = [ev(0, 'user', 'zero'), ev(1, 'assistant.text', 'one')];
    await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);
    c.epoch = 'run1.0'; // the same transcript, now numbered from 1
    c.transcripts[key] = [ev(1, 'user', 'zero'), ev(2, 'assistant.text', 'one')];
    await reconnect(tester, c);
    expect(find.text('zero'), findsOneWidget);
    expect(find.text('one'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('a page of older events that returns after the chat was replaced is dropped', (tester) async {
    final c = SlowHistoryClient()
      ..epoch = 'run1.0'
      ..hold = Completer<void>();
    c.transcripts[key] = [ev(40, 'user', 'forty'), ev(41, 'assistant.text', 'forty-one')];
    c.older = [ev(38, 'user', 'thirty-eight'), ev(39, 'assistant.text', 'thirty-nine')];
    await pumpSession(tester, key, client: c, sessions: [session(key, status: 'idle')]);
    await tester.pump();
    expect(c.sent('history.page'), isNotEmpty, reason: 'the top of a short chat is in view, so earlier events are asked for');

    // Before that page arrives the daemon starts numbering afresh.
    c.epoch = 'run2.0';
    c.transcripts[key] = [ev(1, 'user', 'one'), ev(2, 'assistant.text', 'two')];
    c.inject('event', {'key': key, 'epoch': 'run2.0', 'events': const []});
    await tester.pump();
    await tester.pump();
    expect(find.text('two'), findsOneWidget);

    c.hold!.complete();
    await tester.pump();
    await tester.pump();
    expect(find.text('thirty-eight'), findsNothing, reason: 'that page belonged to the list that was replaced');
    expect(find.text('one'), findsOneWidget);
    expect(find.text('two'), findsOneWidget);
    await finish(tester, c);
  });

  testWidgets('events that arrive while the chat is opening are kept', (tester) async {
    final c = FakeClient()..epoch = 'run1.0';
    c.transcripts[key] = [ev(1, 'user', 'first'), ev(2, 'assistant.text', 'second')];
    c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [session(key, status: 'busy')]});
    await tester.pumpWidget(MaterialApp(home: buildSession(c, key)));
    // The subscribe is on its way; a push lands first.
    c.inject('event', {'key': key, 'epoch': 'run1.0', 'events': [ev(3, 'assistant.text', 'third')]});
    await tester.pump();
    await tester.pump();
    await tester.pump();
    for (final text in ['first', 'second', 'third']) {
      expect(find.text(text), findsOneWidget);
    }
    await finish(tester, c);
  });
}
