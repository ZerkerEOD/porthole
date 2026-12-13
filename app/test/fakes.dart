/// Test doubles shared by the widget tests: a daemon record, session and
/// question payloads, and an in-process client.
library;

import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/client.dart';
import 'package:porthole/files.dart';
import 'package:porthole/models.dart';
import 'package:porthole/prefs.dart';
import 'package:porthole/screens/session.dart';
import 'package:provider/provider.dart';
import 'package:scrollable_positioned_list/scrollable_positioned_list.dart';

DaemonInfo info() => DaemonInfo(id: 'm', name: 'desk', hosts: ['10.0.0.2'], port: 7433, fingerprint: 'fp', token: 't', deviceId: 'd');

Map<String, dynamic> session(String key, {bool pending = false, String pane = '%5', String tmux = 'ph-x', String title = '', String status = 'busy', Map<String, dynamic>? question}) => {
      'key': key,
      'id': key.split(':').last,
      'provider': 'claude',
      'title': title,
      'status': status,
      'running': true,
      'controllable': true,
      'pane_id': pane,
      'tmux_session': tmux,
      'pending': pending,
      'question': ?question,
    };

/// One or two questions; [preview] goes on the first option of the first.
Map<String, dynamic> questionJson({String id = 'toolu_q1', bool multi = false, bool two = false, String? preview}) => {
      'id': id,
      'questions': [
        {
          'question': 'Which transport should the relay use?',
          'header': 'Transport',
          'multiSelect': multi,
          'options': [
            {'label': 'WebSocket', 'description': 'Keeps one socket open', 'preview': ?preview},
            {'label': 'Polling', 'description': 'Simpler, more battery'},
          ],
        },
        if (two)
          {
            'question': 'Ship it today?',
            'header': 'Timing',
            'multiSelect': false,
            'options': [
              {'label': 'Yes', 'description': ''},
              {'label': 'No', 'description': ''},
            ],
          },
      ],
    };

/// An in-process client for widget tests: answers requests itself and
/// injects daemon frames through the real parser.
class FakeClient extends DaemonClient {
  FakeClient() : super(info()) {
    state = ConnState.connected;
  }
  final List<(String, Map<String, dynamic>)> requests = [];
  final Map<String, List<Map<String, dynamic>>> transcripts = {};
  String? refuseQuestion;
  /// When set, session.model and session.effort fail with this message.
  String? refuseSetting;
  String? failPane;
  /// When set, session.subscribe fails with this message.
  String? failSubscribe;
  /// When set, agent.subscribe fails with this message.
  String? failAgent;
  /// The epoch this daemon numbers events under; empty for a daemon from
  /// before epochs, which also ignores `after`.
  String epoch = '';
  /// When set, file.put fails with this message.
  String? failPut;
  /// Images served by file.get, by path: (media type, bytes).
  final Map<String, (String, List<int>)> files = {};
  /// Files the machine serves over HTTP, by path as asked for.
  final Map<String, List<int>> remoteFiles = {};

  /// What was sent with [sendFile] over HTTP.
  final List<({String name, String? key, String? clientId, List<int> bytes})> uploads = [];

  /// When set, an HTTP upload fails with this message.
  String? failUpload;

  /// Paths asked of [statFile] and [fetchFile], in order.
  final List<String> statted = [], fetched = [];
  Directory? _tmp;

  @override
  Future<RemoteFile> statFileNow(String key, String path) async {
    statted.add(path);
    final f = remoteFiles[path];
    if (f == null) throw const FileError('Not available on the machine');
    return RemoteFile(size: f.length, mediaType: 'application/octet-stream', modified: 'm');
  }

  @override
  Future<File?> downloaded(String path, RemoteFile f) async => null;

  @override
  Future<File> fetchFile(String key, String path, {void Function(int received, int total)? onProgress, bool Function()? cancelled}) async {
    fetched.add(path);
    final f = remoteFiles[path];
    if (f == null) throw const FileError('Not available on the machine');
    onProgress?.call(f.length, f.length);
    // Written without waiting: a widget test's clock does not run real I/O.
    final dir = _tmp ??= Directory.systemTemp.createTempSync('porthole-test');
    return File('${dir.path}/${fetched.length}-${fileName(path)}')..writeAsBytesSync(f);
  }

  @override
  Future<({Uint8List bytes, String mediaType})> getImageHttp(String key, String path) async {
    final f = files[path];
    if (f == null) throw const FileError('Not available on the machine');
    return (bytes: Uint8List.fromList(f.$2), mediaType: f.$1);
  }

  @override
  Future<String> uploadFile(LocalFile file, {String? key, String? clientId, void Function(int sent, int total)? onProgress}) async {
    if (failUpload != null) throw FileError(failUpload!);
    final bytes = <int>[];
    await for (final chunk in file.open()) {
      bytes.addAll(chunk);
    }
    onProgress?.call(bytes.length, file.size);
    uploads.add((name: file.name, key: key, clientId: clientId, bytes: bytes));
    return '/state/uploads/${key == null ? 'new-1' : 'sess'}/${file.name}';
  }

  /// The saved output run.log returns.
  String runLogText = 'line 1\nline 2';
  bool runLogTruncated = false;

  void setState(ConnState s) {
    state = s;
    notifyListeners();
  }

  @override
  Future<Map<String, dynamic>> request(String type, [Map<String, dynamic>? payload]) async {
    final p = payload ?? const <String, dynamic>{};
    requests.add((type, p));
    await null; // a microtask, so a plain pump() delivers the answer
    switch (type) {
      case 'session.subscribe':
        if (failSubscribe != null) throw StateError(failSubscribe!);
        final all = transcripts[p['key']] ?? const <Map<String, dynamic>>[];
        final after = p['after'] as int?;
        if (after != null && p['epoch'] != epoch) {
          // A cursor from another numbering: the latest page, and say so.
          return {'ok': true, 'data': {'epoch': epoch, 'events': all, 'has_more': false, 'reset': true}};
        }
        return {
          'ok': true,
          'data': {
            if (epoch.isNotEmpty) 'epoch': epoch,
            'events': after == null ? all : [for (final e in all) if ((e['seq'] as int) > after) e],
            'has_more': false,
          },
        };
      case 'pane.subscribe':
        if (failPane != null) throw StateError(failPane!);
        return {'ok': true, 'data': {'screen': {'lines': ['\$ waiting'], 'width': 80, 'height': 24}}};
      case 'agent.subscribe':
        if (failAgent != null) throw StateError(failAgent!);
        return {'ok': true, 'data': {'key': p['key'], 'agent_id': p['agent_id'], 'events': const [], 'has_more': false}};
      case 'skills.list':
        return {'ok': true, 'data': const []};
      case 'session.run':
        return {
          'ok': true,
          'data': {'id': 'run-1'},
        };
      case 'run.log':
        return {
          'ok': true,
          'data': {'id': p['id'], 'text': runLogText, 'truncated': runLogTruncated},
        };
      case 'file.put':
        if (failPut != null) throw StateError(failPut!);
        return {
          'ok': true,
          'data': {'path': '/work/.porthole/uploads/${p['name']}'},
        };
      case 'file.get':
        final f = files[p['path']];
        if (f == null) throw StateError('not an image under the session folder');
        return {
          'ok': true,
          'data': {'media_type': f.$1, 'data': base64Encode(f.$2), 'bytes': f.$2.length},
        };
      case 'session.model':
        if (refuseSetting != null) throw StateError(refuseSetting!);
        return {'ok': true, 'data': {'key': p['key'], 'reached': 'Model ${p['model']}'}};
      case 'session.effort':
        if (refuseSetting != null) throw StateError(refuseSetting!);
        return {'ok': true, 'data': {'key': p['key'], 'reached': p['effort']}};
      case 'question.answer':
        if (refuseQuestion != null) throw StateError(refuseQuestion!);
        return {'ok': true};
      default:
        return {'ok': true};
    }
  }

  void inject(String type, Map<String, dynamic> payload) => handleFrame({'type': type, 'payload': payload});
  List<Map<String, dynamic>> sent(String type) => [for (final r in requests) if (r.$1 == type) r.$2];
}

/// Opens the session screen. With [prefs] the screen sees them through a
/// provider, as in the app; [positions] reports the chat items on screen.
Future<FakeClient> pumpSession(WidgetTester tester, String key, {List<Map<String, dynamic>>? sessions, FakeClient? client, ChatPrefs? prefs, ItemPositionsListener? positions, Map<String, dynamic>? features}) async {
  final c = client ?? FakeClient();
  c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': sessions ?? [session(key)], 'features': ?features});
  Widget app = MaterialApp(home: SessionScreen(client: c, sessionKey: key, positionsListener: positions));
  if (prefs != null) app = ChangeNotifierProvider.value(value: prefs, child: app);
  await tester.pumpWidget(app);
  await tester.pump();
  await tester.pump();
  return c;
}

/// The session screen for [key] over [c], for a test that pumps it itself.
Widget buildSession(FakeClient c, String key) => SessionScreen(client: c, sessionKey: key);

/// Tears the screen down and cancels the client's timers (cache snapshot,
/// draft save), which would otherwise still be pending when the test ends.
Future<void> finish(WidgetTester tester, FakeClient c) async {
  await tester.pumpWidget(const SizedBox());
  c.close();
}
