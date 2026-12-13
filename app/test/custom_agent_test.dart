import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/providers.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fakes.dart';

Map<String, dynamic> prov(String id, {String? label, String? base, String? color, List<String> modes = const []}) => {
      'id': id,
      'label': label ?? id,
      'enabled': true,
      'installed': true,
      'caps': {'modes': modes, 'mode_switch': modes.isNotEmpty, 'approvals': true},
      'base': ?base,
      'color': ?color,
    };

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('an agent the owner defined on the machine', () {
    final hello = {
      'providers': [
        prov('claude', label: 'Claude', modes: ['default', 'plan', 'acceptEdits', 'auto']),
        prov('chamber', label: 'Qwen (Chamber)', base: 'claude', color: '#7AA2F7', modes: ['default', 'plan', 'acceptEdits', 'auto']),
        prov('pod', base: 'claude'),
        prov('odd', label: 'Odd', base: 'claude', color: 'blue'),
        prov('codex', label: 'Codex'),
      ],
    };

    test('has the name and colour the owner gave it, and its base', () {
      final p = providersFromHello(hello);
      expect(p.keys.toList(), ['claude', 'chamber', 'pod', 'odd', 'codex'], reason: 'the daemon lists an agent after its base');
      final chamber = p['chamber']!;
      expect(chamber.label, 'Qwen (Chamber)');
      expect(chamber.product, 'Qwen (Chamber)');
      expect(chamber.color, const Color(0xFF7AA2F7));
      expect(chamber.base, 'claude');
      expect(chamber.family, 'claude');
      expect(chamber.canStart, isTrue);
      expect(chamber.caps.approvals, isTrue);
    });

    test('without a colour, or with one that is not a colour, it has its base\'s', () {
      final p = providersFromHello(hello);
      expect(p['pod']!.color, p['claude']!.color);
      expect(p['odd']!.color, p['claude']!.color);
      expect(p['pod']!.label, 'pod');
    });

    test('a built-in agent has no base and is its own family', () {
      final p = providersFromHello(hello);
      expect(p['claude']!.base, isNull);
      expect(p['claude']!.family, 'claude');
      expect(p['codex']!.family, 'codex');
      // A daemon cannot make a built-in agent something else.
      final spoof = providersFromHello({
        'providers': [prov('codex', label: 'Codex', base: 'claude', color: '#000000')],
      });
      expect(spoof['codex']!.base, isNull);
      expect(spoof['codex']!.color, builtinProviders.firstWhere((b) => b.id == 'codex').color);
    });

    test('parseHexColor takes #RRGGBB and nothing else', () {
      expect(parseHexColor('#7AA2F7'), const Color(0xFF7AA2F7));
      expect(parseHexColor('#7aa2f7'), const Color(0xFF7AA2F7));
      for (final bad in ['7AA2F7', '#7AA2F', '#7AA2F7FF', 'blue', '', null, 7]) {
        expect(parseHexColor(bad), isNull, reason: '$bad');
      }
    });
  });

  group('a session that was known as its base\'s', () {
    Map<String, dynamic> sess(String key, String provider) => {...session(key), 'provider': provider};

    test('keeps its opened mark under the agent\'s key', () async {
      final c = FakeClient();
      c.inject('hello', {
        'name': 'desk',
        'version': '1',
        'sessions': [sess('claude:s1', 'claude'), sess('claude:s2', 'claude')],
      });
      await c.subscribe('claude:s1');
      expect(c.isOpened('claude:s1'), isTrue);
      final moved = <(String, String)>[];
      c.replaced.listen(moved.add);

      // The owner defines the agent and restarts the daemon: s1 was a
      // session of that home all along.
      c.inject('hello', {
        'name': 'desk',
        'version': '2',
        'providers': [prov('claude', label: 'Claude'), prov('chamber', label: 'Qwen (Chamber)', base: 'claude')],
        'sessions': [sess('chamber:s1', 'chamber'), sess('claude:s2', 'claude'), sess('chamber:s3', 'chamber')],
      });
      await Future<void>.delayed(Duration.zero);
      expect(c.isOpened('chamber:s1'), isTrue);
      expect(c.isOpened('claude:s1'), isFalse);
      // Only the session that was known moved; one that is new did not.
      expect(moved, [('claude:s1', 'chamber:s1')]);
      expect(c.isOpened('chamber:s3'), isFalse);
      c.close();
    });

    test('is left alone while the base still has a session of that id', () async {
      final c = FakeClient();
      c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': [sess('claude:s1', 'claude')]});
      await c.subscribe('claude:s1');
      c.inject('hello', {
        'name': 'desk',
        'version': '2',
        'providers': [prov('claude', label: 'Claude'), prov('chamber', base: 'claude')],
        'sessions': [sess('claude:s1', 'claude'), sess('chamber:s1', 'chamber')],
      });
      expect(c.isOpened('claude:s1'), isTrue);
      expect(c.isOpened('chamber:s1'), isFalse);
      c.close();
    });
  });
}
