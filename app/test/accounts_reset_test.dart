import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/screens/accounts.dart';

import 'fakes.dart';

void main() {
  test('resetText counts down live from resetsAt and appends the clock', () {
    final at = DateTime.now().add(const Duration(hours: 4, minutes: 49, seconds: 30)).toUtc().toIso8601String();
    expect(resetText({'pct': 1, 'resetsAt': at, 'countdown': '9h 00m', 'clock': '22:10'}), 'resets in 4h 49m · 22:10');
  });

  test('resetText falls back to the provider countdown without resetsAt', () {
    expect(resetText({'pct': 42, 'countdown': '2h 10m'}), 'resets in 2h 10m');
  });

  test('resetText says the reset is due when resetsAt has passed', () {
    final at = DateTime.now().subtract(const Duration(minutes: 3)).toUtc().toIso8601String();
    expect(resetText({'pct': 100, 'resetsAt': at}), 'reset due now');
  });

  test('resetText is empty when the window has no reset information', () {
    expect(resetText({'pct': 0}), '');
  });

  // An agent's limits come from its last session, which can be long ago.
  test('a window whose reset has passed reads as empty, with when it reset', () {
    final now = DateTime.utc(2026, 11, 29, 12);
    final live = limitWindow({'used_percent': 42.0, 'window_minutes': 300, 'resets_at': '2026-11-29T15:00:00Z'}, now: now);
    expect(live, {'pct': 42.0, 'resetsAt': '2026-11-29T15:00:00Z'});
    final old = limitWindow({'used_percent': 42.0, 'window_minutes': 300, 'resets_at': '2026-05-08T15:54:00Z'}, now: now);
    expect(old['pct'], 0);
    expect(resetText(old), 'window reset on 2026-05-08; nothing newer on this machine');
    // No reset time at all: shown as reported.
    expect(limitWindow({'used_percent': 7.0}, now: now), {'pct': 7.0, 'resetsAt': null});
  });

  testWidgets('every agent with an account gets a card: limits, its own figures, or why there are none', (tester) async {
    final c = FakeClient();
    final soon = DateTime.now().add(const Duration(hours: 2)).toUtc().toIso8601String();
    c.inject('hello', {
      'name': 'desk',
      'version': '1',
      'sessions': const [],
      'providers': [
        {'id': 'claude', 'label': 'Claude Code', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
        {'id': 'codex', 'label': 'Codex', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
        {'id': 'antigravity', 'label': 'Antigravity', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
        {'id': 'copilot', 'label': 'Copilot', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
      ],
      'accounts': {
        'fetched_at': DateTime.now().toUtc().toIso8601String(),
        'codex': {
          'email': 'me@example.com',
          'seen_at': '2026-05-08T10:54:04Z',
          'rate_limits': {
            'plan': 'plus',
            'primary': {'used_percent': 61.0, 'window_minutes': 300, 'resets_at': soon},
            'secondary': {'used_percent': 9.0, 'window_minutes': 10080, 'resets_at': '2026-05-15T10:54:00Z'},
          },
        },
        'providers': {
          'copilot': {
            'email': 'octocat',
            'stats': [
              {'label': 'AI credits', 'value': '1.75', 'detail': 'this month, from this machine'},
              {'label': 'Premium requests', 'value': '19', 'detail': 'this month, from this machine'},
            ],
            'note': 'Copilot keeps no record of the allowance on this machine.',
          },
          'antigravity': {'email': 'me@example.org', 'note': 'Antigravity keeps no copy of its quota on this machine.'},
        },
      },
    });
    await tester.pumpWidget(MaterialApp(home: AccountsScreen(client: c)));
    await tester.pump();

    expect(find.text('me@example.com'), findsOneWidget);
    expect(find.textContaining('Codex · plus'), findsOneWidget);
    expect(find.text('61%'), findsOneWidget);
    expect(find.text('0%'), findsOneWidget, reason: 'the weekly window reset in May');
    expect(find.text('window reset on 2026-05-15; nothing newer on this machine'), findsOneWidget);

    await tester.scrollUntilVisible(find.text('me@example.org'), 200);
    expect(find.text('octocat'), findsOneWidget);
    expect(find.text('AI credits · this month, from this machine'), findsOneWidget);
    expect(find.text('1.75'), findsOneWidget);
    expect(find.text('19'), findsOneWidget);
    expect(find.text('Copilot keeps no record of the allowance on this machine.'), findsOneWidget);
    expect(find.text('Antigravity keeps no copy of its quota on this machine.'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    c.close();
  });
}
