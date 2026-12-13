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

  // An agent's limits read from its files can be from long ago.
  test('a window whose reset has passed has no figure, only when it reset', () {
    final now = DateTime.utc(2026, 11, 29, 12);
    final live = limitWindow({'used_percent': 42.0, 'window_minutes': 300, 'resets_at': '2026-11-29T15:00:00Z'}, now: now);
    expect(live, {'pct': 42.0, 'resetsAt': '2026-11-29T15:00:00Z'});
    final old = limitWindow({'used_percent': 42.0, 'window_minutes': 300, 'resets_at': '2026-05-08T15:54:00Z'}, now: now);
    expect(old['expired'], true);
    expect(old.containsKey('pct'), isFalse);
    expect(resetText(old), 'reset on 2026-05-08; nothing newer on this machine');
    // No reset time at all, or the zero time a daemon sends for none: shown as reported.
    expect(limitWindow({'used_percent': 7.0}, now: now), {'pct': 7.0, 'resetsAt': null});
    expect(limitWindow({'used_percent': 7.0, 'resets_at': '0001-01-01T00:00:00Z', 'detail': '140 of 300 left'}, now: now), {'pct': 7.0, 'resetsAt': null, 'detail': '140 of 300 left'});
  });

  test('freshness says where the figures come from and how old they are', () {
    final now = DateTime.now().toUtc();
    expect(freshness({'source': 'live', 'as_of': now.toIso8601String()}), 'live · just now');
    expect(freshness({'source': 'files', 'as_of': now.subtract(const Duration(hours: 3)).toIso8601String()}), 'from files · 3h ago');
    expect(freshness({'source': 'files'}), 'from files');
    expect(freshness({'email': 'x'}), '', reason: 'a daemon from before the label');
  });

  const providers = [
    {'id': 'claude', 'label': 'Claude', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
    {'id': 'codex', 'label': 'Codex', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
    {'id': 'antigravity', 'label': 'Antigravity', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
    {'id': 'copilot', 'label': 'Copilot', 'enabled': true, 'installed': true, 'caps': <String, dynamic>{}},
  ];

  Future<FakeClient> open(WidgetTester tester, Map<String, dynamic> accounts) async {
    final c = FakeClient();
    c.inject('hello', {'name': 'desk', 'version': '1', 'sessions': const [], 'providers': providers, 'accounts': accounts});
    await tester.pumpWidget(MaterialApp(home: AccountsScreen(client: c)));
    await tester.pump();
    return c;
  }

  /// The section headings on the page, top to bottom.
  List<String> headings(WidgetTester tester) {
    final found = <(double, String)>[];
    for (final id in ['claude', 'codex', 'antigravity', 'copilot']) {
      final f = find.byKey(ValueKey('acct-header-$id'));
      if (f.evaluate().isEmpty) continue;
      final name = tester.widget<Text>(find.descendant(of: f, matching: find.byType(Text)).first).data!;
      found.add((tester.getTopLeft(f).dy, name));
    }
    found.sort((a, b) => a.$1.compareTo(b.$1));
    return [for (final f in found) f.$2];
  }

  testWidgets('every agent has its own heading; a daemon from before live usage still reads right', (tester) async {
    tester.view.physicalSize = const Size(1200, 4000);
    addTearDown(tester.view.reset);
    final soon = DateTime.now().add(const Duration(hours: 2)).toUtc().toIso8601String();
    final c = await open(tester, {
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
        // As a daemon sends them: in the order of their names.
        'antigravity': {'email': 'me@example.org', 'note': 'Antigravity keeps no copy of its quota on this machine.'},
        'copilot': {
          'email': 'octocat',
          'stats': [
            {'label': 'AI credits', 'value': '1.75', 'detail': 'CLI on this machine since 1 Nov'},
            {'label': 'Premium requests', 'value': '19', 'detail': 'CLI on this machine since 1 Nov'},
          ],
          'note': 'Copilot keeps no record of the allowance on this machine.',
        },
      },
    });
    // Opening the page asks the machine, without forcing it.
    expect(c.sent('accounts.get').single, isEmpty);

    // One heading per agent that was found, in the machine's order. Nothing
    // is known about Claude Code here, so it has none, and claude-swap, which
    // is not on the machine, is not mentioned.
    expect(headings(tester), ['Codex', 'Antigravity', 'Copilot']);
    expect(find.text('Claude accounts (via cswap)'), findsNothing);
    expect(find.textContaining('claude-swap'), findsNothing);

    // Codex: the account and plan on the card, the agent's name above it.
    expect(find.text('me@example.com'), findsOneWidget);
    expect(find.text('plus plan'), findsOneWidget);
    expect(find.text('61%'), findsOneWidget);
    // The weekly window reset in May: said, not drawn as an empty bar.
    expect(find.text('0%'), findsNothing);
    expect(find.text('reset on 2026-05-15; nothing newer on this machine'), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('acct-codex')), matching: find.byType(LinearProgressIndicator)), findsOneWidget);

    expect(find.text('octocat'), findsOneWidget);
    expect(find.text('AI credits · CLI on this machine since 1 Nov'), findsOneWidget);
    expect(find.text('1.75'), findsOneWidget);
    expect(find.text('19'), findsOneWidget);
    expect(find.text('Copilot keeps no record of the allowance on this machine.'), findsOneWidget);
    expect(find.text('me@example.org'), findsOneWidget);
    expect(find.text('Antigravity keeps no copy of its quota on this machine.'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    c.close();
  });

  testWidgets('live figures: where they come from, limits of any shape, and what could not be refreshed', (tester) async {
    tester.view.physicalSize = const Size(1200, 4000);
    addTearDown(tester.view.reset);
    final now = DateTime.now().toUtc();
    final in2h = now.add(const Duration(hours: 2, minutes: 30)).toIso8601String();
    final in30d = now.add(const Duration(days: 30, hours: 1)).toIso8601String();
    final c = await open(tester, {
      'fetched_at': now.toIso8601String(),
      'claude': {
        'fetched_at': now.subtract(const Duration(minutes: 2)).toIso8601String(),
        'raw': {
          'accounts': [
            {'email': 'work1@example.com', 'alias': 'work1', 'active': true, 'usageStatus': 'ok', 'usage': {'fiveHour': {'pct': 12, 'resetsAt': in2h}}},
          ],
        },
      },
      'codex': {
        'email': 'me@example.com',
        'source': 'live',
        'as_of': now.toIso8601String(),
        'seen_at': now.toIso8601String(),
        'plan': 'plus',
        'rate_limits': {
          'plan': 'plus',
          'primary': {'used_percent': 31.0, 'window_minutes': 300, 'resets_at': in2h},
          'secondary': {'used_percent': 54.0, 'window_minutes': 10080, 'resets_at': in30d},
        },
        'stats': [
          {'label': 'Limit resets', 'value': '3', 'detail': 'granted, not used'},
        ],
      },
      'providers': {
        'copilot': {
          'email': 'octocat',
          'source': 'live',
          'as_of': now.subtract(const Duration(minutes: 4)).toIso8601String(),
          'plan': 'individual',
          'limits': [
            {'label': 'Premium requests', 'used_percent': 53.3, 'resets_at': in30d, 'detail': '140 of 300 left'},
          ],
          'note': "The plan's figures are GitHub's own.",
          'live_error': 'gh did not answer in time',
        },
        'antigravity': {'email': 'me@example.org', 'source': 'files', 'refreshing': true, 'note': 'No figures on this machine.'},
      },
    });
    expect(headings(tester), ['Claude Code', 'Codex', 'Antigravity', 'Copilot']);
    String detail(String id) => tester.widgetList<Text>(find.descendant(of: find.byKey(ValueKey('acct-header-$id')), matching: find.byType(Text))).last.data!;
    expect(detail('claude'), 'via claude-swap · 2m ago');
    expect(detail('codex'), 'live · just now');
    expect(detail('copilot'), 'live · 4m ago');
    expect(detail('antigravity'), 'from files');
    // The machine is still asking Antigravity.
    expect(find.descendant(of: find.byKey(const ValueKey('acct-header-antigravity')), matching: find.byKey(const ValueKey('acct-refreshing'))), findsOneWidget);
    expect(find.byKey(const ValueKey('acct-refreshing')), findsOneWidget);

    expect(find.text('31%'), findsOneWidget);
    expect(find.text('54%'), findsOneWidget);
    expect(find.text('Limit resets · granted, not used'), findsOneWidget);

    // A limit with a name: the name above its bar, what is left under it.
    final copilot = find.byKey(const ValueKey('acct-copilot'));
    expect(find.descendant(of: copilot, matching: find.text('Premium requests')), findsOneWidget);
    expect(find.descendant(of: copilot, matching: find.text('53%')), findsOneWidget);
    expect(find.descendant(of: copilot, matching: find.textContaining('140 of 300 left · resets in 30d')), findsOneWidget);
    expect(find.text('individual plan'), findsOneWidget);
    expect(find.text('Could not refresh: gh did not answer in time'), findsOneWidget);

    // An update pushed when a CLI has answered redraws the page.
    c.inject('accounts.update', {
      'fetched_at': now.toIso8601String(),
      'providers': {
        'antigravity': {
          'email': 'me@example.org',
          'source': 'live',
          'as_of': now.toIso8601String(),
          'limits': [
            {'label': 'Gemini weekly', 'used_percent': 0, 'resets_at': '0001-01-01T00:00:00Z'},
            {'label': 'Gemini 5h', 'used_percent': 12.5, 'resets_at': '0001-01-01T00:00:00Z', 'detail': 'Resets in 3h'},
          ],
        },
      },
    });
    await tester.pump();
    expect(find.byKey(const ValueKey('acct-refreshing')), findsNothing);
    expect(headings(tester), ['Antigravity']);
    expect(detail('antigravity'), 'live · just now');
    expect(find.text('Gemini weekly'), findsOneWidget);
    expect(find.text('Resets in 3h'), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('acct-antigravity')), matching: find.byType(LinearProgressIndicator)), findsNWidgets(2));
    await tester.pumpWidget(const SizedBox());
    c.close();
  });

  testWidgets('figures that are all from before their windows reset become one line', (tester) async {
    final c = await open(tester, {
      'codex': {
        'email': 'me@example.com',
        'source': 'files',
        'as_of': '2026-05-08T10:54:04Z',
        'seen_at': '2026-05-08T10:54:04Z',
        'rate_limits': {
          'plan': 'plus',
          'primary': {'used_percent': 1.0, 'window_minutes': 300, 'resets_at': '2026-05-08T15:54:00Z'},
          'secondary': {'used_percent': 0.0, 'window_minutes': 10080, 'resets_at': '2026-05-15T10:54:00Z'},
        },
      },
    });
    expect(find.text('No current figures. Last seen on this machine on 2026-05-08.'), findsOneWidget);
    expect(find.descendant(of: find.byKey(const ValueKey('acct-codex')), matching: find.byType(LinearProgressIndicator)), findsNothing);
    expect(find.text('0%'), findsNothing);
    expect(find.textContaining('from files · on 2026-05-08'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    c.close();
  });

  testWidgets('pulling the page down asks again, and says a person asked', (tester) async {
    final c = await open(tester, {
      'codex': {'email': 'me@example.com', 'source': 'files'},
    });
    await tester.fling(find.byType(ListView), const Offset(0, 400), 1200);
    await tester.pumpAndSettle();
    expect(c.sent('accounts.get'), [isEmpty, {'force': true}]);
    await tester.pumpWidget(const SizedBox());
    c.close();
  });
}
