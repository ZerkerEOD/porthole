import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/screens/accounts.dart';
import 'package:porthole/widgets/usage_card.dart';

import 'fakes.dart';

Map<String, dynamic> _prov(String id, String label, {String? base, String? color}) => {
      'id': id,
      'label': label,
      'enabled': true,
      'installed': true,
      'caps': const <String, dynamic>{},
      'base': ?base,
      'color': ?color,
    };

/// Opens the page of a machine that has Claude Code and one agent the owner
/// built on it, with [accounts] as its account view.
Future<FakeClient> open(WidgetTester tester, Map<String, dynamic> accounts) async {
  tester.view.physicalSize = const Size(1200, 5000);
  addTearDown(tester.view.reset);
  final c = FakeClient();
  c.inject('hello', {
    'name': 'desk',
    'version': '1',
    'sessions': const [],
    'providers': [_prov('claude', 'Claude'), _prov('chamber', 'Qwen (Chamber)', base: 'claude', color: '#7AA2F7'), _prov('codex', 'Codex')],
    'accounts': accounts,
  });
  await tester.pumpWidget(MaterialApp(home: AccountsScreen(client: c)));
  await tester.pump();
  return c;
}

Future<void> close(WidgetTester tester, FakeClient c) async {
  await tester.pumpWidget(const SizedBox());
  c.close();
}

Map<String, dynamic> window(int tokens, {int messages = 1, int sessions = 1}) => {'input': tokens ~/ 10, 'output': tokens ~/ 10, 'cache_read': tokens - 2 * (tokens ~/ 10), 'messages': messages, 'sessions': sessions};

void main() {
  final soon = DateTime.now().add(const Duration(hours: 2)).toUtc().toIso8601String();
  final later = DateTime.now().add(const Duration(days: 3)).toUtc().toIso8601String();
  final now = DateTime.now().toUtc().toIso8601String();

  group('Claude Code without claude-swap', () {
    testWidgets('the login is named, and the allowances come from the status line', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'direct': {
          'claude': {
            'email': 'me@example.com',
            'org': 'Example',
            'plan': 'max',
            'auth': 'subscription',
            'home': '/home/me/.claude',
            'quota_feed': 'on',
            'source': 'statusline',
            'as_of': now,
            'rate_limits': {
              'plan': 'max',
              'primary': {'used_percent': 37.0, 'window_minutes': 300, 'resets_at': soon},
              'secondary': {'used_percent': 76.0, 'window_minutes': 10080, 'resets_at': later},
            },
          },
        },
      });
      expect(find.textContaining('claude-swap was not found'), findsNothing);
      expect(find.text('me@example.com'), findsOneWidget);
      expect(find.text('Example · max plan'), findsOneWidget);
      expect(find.text('37%'), findsOneWidget);
      expect(find.text('76%'), findsOneWidget);
      expect(find.textContaining('status line · just now'), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-header-claude')), findsOneWidget);
      await close(tester, c);
    });

    testWidgets('without the status line it says how to get the allowances', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'direct': {
          'claude': {'email': 'me@example.com', 'plan': 'pro', 'auth': 'subscription', 'quota_feed': 'off'},
        },
      });
      expect(find.text('me@example.com'), findsOneWidget);
      expect(find.textContaining('porthole install-statusline'), findsOneWidget);
      // Nothing about a tool that is not on the machine.
      expect(find.textContaining('claude-swap'), findsNothing);
      await close(tester, c);
    });

    test('what is said under the login', () {
      expect(directNote({'signed_out': true}), contains('Nobody is signed in'));
      expect(directNote({'auth': 'subscription', 'quota_feed': 'waiting'}), contains('after the next reply'));
      expect(directNote({'auth': 'api_key', 'quota_feed': 'off'}), contains('a key'));
      expect(directNote({'auth': 'subscription', 'quota_feed': 'on', 'rate_limits': {}}), isNull);
      expect(directNote({'auth': 'subscription'}), isNull);
      expect(freshness({'source': 'statusline'}), 'status line');
    });

    testWidgets('nothing is said about an agent that was not found', (tester) async {
      // No login, no claude-swap, no sessions counted: no Claude section,
      // and no word about claude-swap.
      final c = await open(tester, {'fetched_at': now});
      expect(find.byKey(const ValueKey('acct-header-claude')), findsNothing);
      expect(find.textContaining('claude-swap'), findsNothing);
      expect(find.byKey(const ValueKey('acct-none')), findsOneWidget);
      expect(find.textContaining('Pull down to ask again.'), findsOneWidget);
      await close(tester, c);
    });

    testWidgets('a CLI nobody is signed in to has no section, unless its sessions were counted', (tester) async {
      var c = await open(tester, {
        'fetched_at': now,
        'direct': {
          'claude': {'signed_out': true, 'home': '/home/me/.claude'},
        },
      });
      expect(find.byKey(const ValueKey('acct-header-claude')), findsNothing);
      expect(find.byKey(const ValueKey('acct-none')), findsOneWidget);
      await close(tester, c);

      c = await open(tester, {
        'fetched_at': now,
        'direct': {
          'claude': {'signed_out': true, 'home': '/home/me/.claude'},
        },
        'usage': {
          'agents': {
            'claude': {'today': window(1000), 'd7': window(1000), 'd30': window(1000)},
          },
        },
      });
      expect(find.byKey(const ValueKey('acct-header-claude')), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-note-claude')), findsOneWidget);
      expect(find.byKey(const ValueKey('usage-claude')), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-claude-direct')), findsNothing);
      await close(tester, c);
    });
  });

  group('Claude Code with claude-swap', () {
    Map<String, dynamic> cswap(List<String> emails) => {
          'fetched_at': now,
          'raw': {
            'accounts': [
              for (final e in emails) {'email': e, 'active': e == emails.first, 'usage': const <String, dynamic>{}},
            ],
          },
        };

    testWidgets('a login claude-swap lists is shown once, by claude-swap', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'claude': cswap(['Me@Example.com', 'other@example.com']),
        'direct': {
          'claude': {'email': 'me@example.com', 'auth': 'subscription', 'quota_feed': 'off'},
        },
      });
      expect(find.text('Me@Example.com'), findsOneWidget);
      expect(find.text('me@example.com'), findsNothing);
      expect(find.byKey(const ValueKey('acct-claude-direct')), findsNothing);
      expect(find.byKey(const ValueKey('acct-header-claude')), findsOneWidget);
      await close(tester, c);
    });

    testWidgets('a login it does not list gets a card of its own', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'claude': cswap(['other@example.com']),
        'direct': {
          'claude': {'email': 'me@example.com', 'auth': 'subscription', 'quota_feed': 'waiting'},
        },
      });
      expect(find.text('other@example.com'), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-claude-direct')), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-header-claude')), findsOneWidget, reason: 'one Claude section, not two');
      await close(tester, c);
    });
  });

  group('token counts', () {
    final usage = {
      'tz': 'Europe/London',
      'today': '2026-12-13',
      'agents': {
        'claude': {
          'today': window(1200000, messages: 40, sessions: 3),
          'd7': window(8000000, messages: 300, sessions: 9),
          'd30': window(66500000000, messages: 242000, sessions: 80),
          'models': [
            {'model': 'claude-fable-5-2', 'today': window(1000000), 'd7': window(6000000), 'd30': window(60000000000)},
            {'model': 'claude-haiku-5-5', 'today': window(200000), 'd7': window(2000000), 'd30': window(6500000000)},
          ],
        },
        'chamber': {
          'today': window(80000),
          'd7': window(80000),
          'd30': window(80000),
          'models': [
            {'model': 'qwen3.8-flash-next', 'today': window(80000), 'd7': window(80000), 'd30': window(80000)},
          ],
          'cost': {'today': 0.016, 'd7': 0.016, 'd30': 4.5},
        },
        'codex': {'today': const <String, dynamic>{}, 'd7': const <String, dynamic>{}, 'd30': const <String, dynamic>{}},
      },
    };

    testWidgets('each agent has its counts under its own heading', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'direct': {
          'claude': {'email': 'me@example.com', 'auth': 'subscription', 'quota_feed': 'on'},
        },
        'providers': {
          'chamber': {'signed_out': true, 'home': '/home/me/.claude-q'},
        },
        'usage': usage,
      });
      final claude = find.byKey(const ValueKey('usage-claude'));
      final chamber = find.byKey(const ValueKey('usage-chamber'));
      expect(claude, findsOneWidget);
      expect(chamber, findsOneWidget);
      Finder within(Finder card, String text) => find.descendant(of: card, matching: find.text(text));

      // Claude: the three windows, and a row per model.
      expect(within(claude, '1.2M'), findsOneWidget);
      expect(within(claude, '8.0M'), findsOneWidget);
      expect(within(claude, '66.5B'), findsOneWidget);
      expect(within(claude, '242000'), findsOneWidget);
      expect(within(claude, 'claude-fable-5-2'), findsOneWidget);
      expect(within(claude, 'claude-haiku-5-5'), findsOneWidget);
      expect(within(claude, 'Cost (estimate)'), findsNothing);

      // The agent: its own heading and colour, no account card, a line
      // saying why, its one model and the cost at the owner's prices.
      expect(find.byKey(const ValueKey('acct-header-chamber')), findsOneWidget);
      expect(find.byKey(const ValueKey('acct-chamber')), findsNothing);
      expect(find.byKey(const ValueKey('acct-note-chamber')), findsOneWidget);
      expect(find.textContaining('Qwen (Chamber) runs against the server'), findsOneWidget);
      expect(within(chamber, 'qwen3.8-flash-next'), findsOneWidget);
      expect(within(chamber, 'Cost (estimate)'), findsOneWidget);
      expect(within(chamber, '4.50'), findsOneWidget);
      expect(within(chamber, '0.016'), findsNWidgets(2));
      final dot = tester.widget<Container>(find.descendant(of: find.byKey(const ValueKey('acct-header-chamber')), matching: find.byType(Container)).first);
      expect((dot.decoration as BoxDecoration).color, const Color(0xFF7AA2F7));

      // An agent that was not used says so.
      expect(find.descendant(of: find.byKey(const ValueKey('usage-codex')), matching: find.text('No use in the last 30 days.')), findsOneWidget);
      await close(tester, c);
    });

    testWidgets('while earlier sessions are read, the card says the figures will grow', (tester) async {
      final c = await open(tester, {
        'fetched_at': now,
        'usage': {...usage, 'backfilling': true},
      });
      expect(find.text('Still reading earlier sessions: the figures will grow.'), findsNWidgets(2));
      expect(find.descendant(of: find.byKey(const ValueKey('usage-codex')), matching: find.text('Reading earlier sessions…')), findsOneWidget);
      await close(tester, c);
    });

    test('totals and money', () {
      expect(UsageCard.tokensOf({'input': 1, 'output': 2, 'cache_read': 3, 'cache_write': 4, 'messages': 9}), 10);
      expect(UsageCard.tokensOf(null), 0);
      expect(UsageCard.money(0.016), '0.016');
      expect(UsageCard.money(4.5), '4.50');
      expect(UsageCard.money(1234.5), '1235');
    });
  });
}
