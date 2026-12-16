import 'package:flutter/material.dart';

import '../models.dart';

/// The token counts of one agent: today, the last 7 days and the last 30,
/// as the machine added them up from the agent's own session files.
///
/// [usage] is one entry of `accounts.usage.agents`: `today`, `d7` and `d30`
/// with `input`, `output`, `cache_read`, `cache_write`, `messages` and
/// `sessions`; `models` with the same per model (and, for an agent that
/// fronts several services, the `group` and `label` of each); and `cost`:
/// an estimate when the machine's owner gave the agent prices, or with
/// `source: recorded` what the agent itself recorded its replies cost.
class UsageCard extends StatelessWidget {
  const UsageCard({super.key, required this.usage, this.backfilling = false});
  final Map<String, dynamic> usage;

  /// The machine is still reading sessions from before it kept counts.
  final bool backfilling;

  static const _windows = ['today', 'd7', 'd30'];

  static int _n(Object? window, String field) => window is Map<String, dynamic> ? (window[field] as num? ?? 0).toInt() : 0;

  /// Every token of a window, read or written.
  static int tokensOf(Object? window) => _n(window, 'input') + _n(window, 'output') + _n(window, 'cache_read') + _n(window, 'cache_write');

  /// The models in runs of the same service, in the order the machine
  /// listed them (the most used first), each service where its first model
  /// stands.
  static List<(String, List<Map<String, dynamic>>)> _groups(List<Map<String, dynamic>> models) {
    final out = <(String, List<Map<String, dynamic>>)>[];
    final at = <String, int>{};
    for (final m in models) {
      final g = m['group'] as String? ?? '';
      final i = at[g];
      if (i == null) {
        at[g] = out.length;
        out.add((g, [m]));
      } else {
        out[i].$2.add(m);
      }
    }
    return out;
  }

  /// A cost with as many digits as its size needs.
  static String money(num v) => v >= 100 ? v.toStringAsFixed(0) : (v >= 1 ? v.toStringAsFixed(2) : v.toStringAsFixed(3));

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.labelSmall?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final used = tokensOf(usage['d30']) > 0 || _n(usage['d30'], 'messages') > 0;
    final models = [
      for (final m in usage['models'] as List? ?? const [])
        if (m is Map<String, dynamic>) m,
    ];
    final cost = usage['cost'] as Map<String, dynamic>?;
    final recorded = cost?['source'] == 'recorded';
    final grouped = models.any((m) => (m['group'] as String? ?? '').isNotEmpty);
    String name(Map<String, dynamic> m) {
      final label = m['label'] as String? ?? '';
      return grouped && label.isNotEmpty ? label : (m['model'] as String? ?? '?');
    }

    Widget row(String label, List<String> cells, {bool strong = false, bool dim = false}) => Padding(
          padding: const EdgeInsets.symmetric(vertical: 2),
          child: Row(children: [
            Expanded(flex: 5, child: Text(label, style: dim ? muted : theme.textTheme.labelMedium, overflow: TextOverflow.ellipsis)),
            for (final c in cells)
              Expanded(
                flex: 3,
                child: Text(c, textAlign: TextAlign.right, style: dim ? muted : TextStyle(fontSize: 13, fontWeight: strong ? FontWeight.w700 : FontWeight.w400)),
              ),
          ]),
        );
    List<String> counts(String field) => [for (final w in _windows) compactTokens(_n(usage[w], field))];

    return Card(
      margin: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('Tokens', style: TextStyle(fontWeight: FontWeight.w600)),
          const SizedBox(height: 6),
          if (!used)
            Text(backfilling ? 'Reading earlier sessions…' : 'No use in the last 30 days.', style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.onSurfaceVariant))
          else ...[
            row('', const ['Today', '7 days', '30 days'], dim: true),
            row('All', [for (final w in _windows) compactTokens(tokensOf(usage[w]))], strong: true),
            row('Input', counts('input')),
            row('Output', counts('output')),
            row('Cache read', counts('cache_read')),
            row('Cache write', counts('cache_write')),
            row('Replies', [for (final w in _windows) '${_n(usage[w], 'messages')}']),
            row('Sessions', [for (final w in _windows) '${_n(usage[w], 'sessions')}']),
            if (cost != null) row(recorded ? 'Cost' : 'Cost (estimate)', [for (final w in _windows) money(cost[w] as num? ?? 0)], strong: true),
            if (models.length > 1 || grouped) ...[
              const Divider(height: 14),
              // Under each service's name when the agent fronts several,
              // the most used service first.
              for (final g in _groups(models)) ...[
                if (g.$1.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 4, bottom: 2), child: Text(g.$1, key: ValueKey('usage-group-${g.$1}'), style: theme.textTheme.labelMedium?.copyWith(color: theme.colorScheme.primary, fontWeight: FontWeight.w600))),
                for (final m in g.$2) row(name(m), [for (final w in _windows) compactTokens(tokensOf(m[w]))]),
              ],
            ] else if (models.length == 1)
              Padding(padding: const EdgeInsets.only(top: 4), child: Text(models.single['model'] as String? ?? '', style: muted)),
            if (cost != null)
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text(recorded ? 'The cost is what the agent recorded for its replies.' : 'The cost is the token counts at the prices set for this agent on the machine.', style: muted),
              ),
            if (backfilling) Padding(padding: const EdgeInsets.only(top: 4), child: Text('Still reading earlier sessions: the figures will grow.', style: muted)),
          ],
        ]),
      ),
    );
  }
}
