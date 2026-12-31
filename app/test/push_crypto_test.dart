import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/notice_text.dart';
import 'package:porthole/push_crypto.dart';

/// The same vectors the daemon (daemon/internal/push/vectors_test.go) and the
/// iOS notification service extension are checked against.
Map<String, dynamic> fixture(String name) => jsonDecode(File('../proto/testdata/$name').readAsStringSync()) as Map<String, dynamic>;

Uint8List unhex(String s) => Uint8List.fromList([for (var i = 0; i < s.length; i += 2) int.parse(s.substring(i, i + 2), radix: 16)]);
String hex(List<int> b) => b.map((x) => x.toRadixString(16).padLeft(2, '0')).join();
String b64url(List<int> b) => base64Url.encode(b).replaceAll('=', '');

void main() {
  final vectors = fixture('push_vectors.json');

  test('the phone derives the key the daemon derived', () async {
    for (final v in (vectors['valid'] as List).cast<Map<String, dynamic>>()) {
      final keys = await PushKeys.fromSeed(unhex(v['phone_priv'] as String));
      expect(keys.publicKeyB64, b64url(unhex(v['phone_pub'] as String)), reason: v['name'] as String);
      final key = await keys.derive(b64url(unhex(v['daemon_pub'] as String)));
      expect(hex(key), v['key'], reason: v['name'] as String);
    }
  });

  test('a sealed notice opens to the text the daemon sealed', () async {
    final valid = (vectors['valid'] as List).cast<Map<String, dynamic>>();
    expect(valid, isNotEmpty);
    for (final v in valid) {
      final n = await decryptNotice(unhex(v['key'] as String), v['sealed'] as String);
      expect(n, jsonDecode(v['plaintext'] as String), reason: v['name'] as String);
    }
    // Text outside ASCII survives the trip.
    final other = await decryptNotice(unhex(valid[1]['key'] as String), valid[1]['sealed'] as String);
    expect(other!['t'], 'Überprüfung der Zahlen — 日本語のタイトル ✅');
    expect(other['d'], 'büro');
  });

  test('a changed, truncated or foreign notice does not open', () async {
    final invalid = (vectors['invalid'] as List).cast<Map<String, dynamic>>();
    expect(invalid, hasLength(4));
    for (final v in invalid) {
      expect(await decryptNotice(unhex(v['key'] as String), v['sealed'] as String), isNull, reason: v['name'] as String);
    }
    expect(await decryptNotice(unhex((vectors['valid'] as List).first['key'] as String), 'not base64 !!'), isNull);
  });

  test('notification text matches the shared cases', () {
    final cases = (fixture('notice_text.json')['cases'] as List).cast<Map<String, dynamic>>();
    expect(cases.length, greaterThan(8));
    for (final c in cases) {
      final t = pushNoticeText(kind: c['kind'] as String, title: c['title'] as String?, machine: c['machine'] as String?, names: c['names'] as bool);
      expect((t.title, t.subtitle, t.body, t.thread), (c['want_title'], c['want_subtitle'], c['want_body'], c['want_thread']), reason: '$c');
    }
  });

  test('the sessions of a machine share a stack, and each machine has its own', () {
    final a = pushNoticeText(kind: 'permission', title: 'One', machine: 'desk', names: true);
    final b = pushNoticeText(kind: 'done', title: 'Two', machine: 'desk', names: true);
    final c = pushNoticeText(kind: 'done', title: 'Three', machine: 'attic', names: true);
    expect(a.thread, b.thread);
    expect(c.thread, isNot(a.thread));
    expect((a.subtitle, c.subtitle), ('desk', 'attic'), reason: 'the stack says which machine');
    // A notice raised while connected lands in the stack a push of that
    // machine lands in, also when the person gave the machine another name.
    final live = liveNoticeText(kind: 'input', title: 'One', machine: 'My desk', daemonName: 'desk', detail: 'Waiting for your input', names: true);
    expect((live.subtitle, live.thread), ('My desk', a.thread));
    // With names off there is one stack and no machine in it.
    final off = pushNoticeText(kind: 'done', title: 'One', machine: 'desk', names: false);
    expect((off.subtitle, off.thread), ('', 'porthole'));
  });

  test('with names off nothing in the text comes from the notice', () {
    for (final kind in ['permission', 'input', 'done', 'error']) {
      final t = pushNoticeText(kind: kind, title: 'secret-project', machine: 'office-mac', names: false);
      expect('${t.title} ${t.subtitle} ${t.body} ${t.thread}', isNot(anyOf(contains('secret-project'), contains('office-mac'))));
      final live = liveNoticeText(kind: kind, title: 'secret-project', machine: 'office-mac', detail: 'Wants to run secret-tool', names: false);
      expect('${live.title} ${live.subtitle} ${live.body} ${live.thread}', isNot(anyOf(contains('secret'), contains('office-mac'))));
    }
    final on = liveNoticeText(kind: 'permission', title: 'Fix login', machine: 'desk', detail: 'Wants to run Bash', names: true);
    expect((on.title, on.subtitle, on.body), ('Fix login', 'desk', 'Wants to run Bash'));
  });
}
