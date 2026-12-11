import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/prefs.dart';
import 'package:porthole/push.dart';
import 'package:porthole/push_ext.dart';
import 'package:shared_preferences/shared_preferences.dart';

String hex(List<int> b) => b.map((x) => x.toRadixString(16).padLeft(2, '0')).join();
Uint8List unhex(String s) => Uint8List.fromList([for (var i = 0; i < s.length; i += 2) int.parse(s.substring(i, i + 2), radix: 16)]);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  final valid = ((jsonDecode(File('../proto/testdata/push_vectors.json').readAsStringSync()) as Map<String, dynamic>)['valid'] as List).cast<Map<String, dynamic>>();
  String entry(String machine, int i) => '$machine:${base64Url.encode(unhex(valid[i]['key'] as String))}';

  /// What the app last handed the notification service extension.
  late List<(List<Uint8List>, bool)> written;
  final real = writePushExtension;

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    FlutterSecureStorage.setMockInitialValues({});
    written = [];
    writePushExtension = (keys, names) async => written.add((keys, names));
  });
  tearDown(() => writePushExtension = real);

  test('a tapped push opens with whichever paired machine sealed it', () async {
    final keys = [entry('machine-a', 0), entry('machine-b', 2)];
    final fromB = await openPushPayload({'ct': valid[2]['sealed'], 'v': '1'}, keys);
    expect(fromB!['s'], 'copilot:7');
    expect(fromB['k'], 'done');
    final fromA = await openPushPayload({'ct': valid[0]['sealed']}, keys);
    expect(fromA!['s'], 'claude:9f2c1e');
    // A push from a machine this phone has no key for, and data that is not a push.
    expect(await openPushPayload({'ct': valid[1]['sealed']}, keys), isNull);
    expect(await openPushPayload({'other': 'x'}, keys), isNull);
    expect(await openPushPayload({'ct': 42}, keys), isNull);
    expect(await openPushPayload({'ct': valid[0]['sealed']}, const []), isNull);
  });

  test('stored entries become raw keys, and broken ones are skipped', () {
    final good = entry('m1', 0);
    final keys = pushKeyBytes([good, 'no-separator', 'm2:not base64', 'm3:${base64Url.encode([1, 2, 3])}']);
    expect(keys, hasLength(1));
    expect(keys.single, unhex(valid[0]['key'] as String));
  });

  test('pairing, forgetting and the names switch each reach the extension', () async {
    await rememberPushKey('m1', unhex(valid[0]['key'] as String));
    expect(written.last.$1.single, unhex(valid[0]['key'] as String));
    expect(written.last.$2, isTrue, reason: 'names are shown unless turned off');

    await rememberPushKey('m2', unhex(valid[1]['key'] as String));
    expect(written.last.$1, hasLength(2));
    // Pairing the same machine again replaces its key.
    await rememberPushKey('m1', unhex(valid[2]['key'] as String));
    expect(written.last.$1.map(hex), unorderedEquals([valid[2]['key'], valid[1]['key']]));

    final prefs = NoticePrefs()..onChanged = (names) => PushService.syncExtension(names: names);
    await prefs.load();
    expect(prefs.names, isTrue);
    await prefs.setNames(false);
    await pumpEventQueue();
    expect(written.last.$2, isFalse);
    expect(written.last.$1, hasLength(2), reason: 'the keys stay when only the switch moves');
    expect(await NoticePrefs.readNames(), isFalse, reason: 'the choice outlives the app');

    await forgetPushKey('m2');
    expect(written.last.$1, hasLength(1));
    expect(written.last.$2, isFalse);
    await forgetPushKey('m1');
    expect(written.last.$1, isEmpty);
  });
}
