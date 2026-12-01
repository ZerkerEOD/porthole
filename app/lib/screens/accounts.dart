import 'package:flutter/material.dart';

import '../client.dart';
import '../main.dart';
import '../providers.dart';

/// Opens the Accounts & usage page for one machine.
Future<void> showAccountsSheet(BuildContext context, DaemonClient client) {
  return Navigator.of(context).push(MaterialPageRoute(builder: (_) => AccountsScreen(client: client)));
}

/// Account usage for one machine: a page with a back button. Opening it
/// asks the machine for current figures; pulling down asks again.
class AccountsScreen extends StatefulWidget {
  const AccountsScreen({super.key, required this.client});
  final DaemonClient client;

  @override
  State<AccountsScreen> createState() => _AccountsScreenState();
}

class _AccountsScreenState extends State<AccountsScreen> {
  @override
  void initState() {
    super.initState();
    // The machine reads its agents' usage when someone looks, not on a timer.
    widget.client.refreshAccounts().catchError((_) {});
  }

  @override
  Widget build(BuildContext context) {
    final client = widget.client;
    return Scaffold(
      appBar: AppBar(title: Text('Accounts & usage · ${client.info.displayName}')),
      body: RefreshIndicator(
        onRefresh: () => client.refreshAccounts(force: true).catchError((_) {}),
        child: ListenableBuilder(listenable: client, builder: (context, _) => _AccountsBody(client: client)),
      ),
    );
  }
}

class _AccountsBody extends StatelessWidget {
  const _AccountsBody({required this.client});
  final DaemonClient client;

  @override
  Widget build(BuildContext context) {
    final a = client.accounts ?? {};
    final claude = a['claude'] as Map<String, dynamic>?;
    final codex = a['codex'] as Map<String, dynamic>?;
    final rows = <Widget>[];

    // Claude Code: one card per account claude-swap manages.
    final claudeInfo = client.provider('claude');
    if (claude != null) {
      final raw = claude['raw'];
      final fetchedAt = DateTime.tryParse(claude['fetched_at'] as String? ?? '');
      rows.add(_AgentHeader(info: claudeInfo, detail: 'via claude-swap${fetchedAt != null ? ' · ${relAgo(fetchedAt)}' : ''}'));
      if (raw is Map<String, dynamic>) {
        for (final acc in (raw['accounts'] as List? ?? [])) {
          final m = acc as Map<String, dynamic>;
          final usage = m['usage'] as Map<String, dynamic>?;
          rows.add(_AccountCard(
            title: m['email'] as String? ?? '?',
            subtitle: [if (m['organizationName'] != null) m['organizationName'] as String, if (m['alias'] != null) '(${m['alias']})'].join(' '),
            active: m['active'] == true,
            status: m['usageStatus'] as String? ?? '',
            windows: [
              if (usage?['fiveHour'] is Map) ('5h', usage!['fiveHour'] as Map<String, dynamic>),
              if (usage?['sevenDay'] is Map) ('7d', usage!['sevenDay'] as Map<String, dynamic>),
              for (final w in (usage?['scoped'] as List? ?? [])) ((w as Map<String, dynamic>)['name'] as String? ?? 'model', w),
            ],
          ));
        }
      }
    } else {
      rows.add(_AgentHeader(info: claudeInfo, detail: ''));
      rows.add(Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
        child: Text('claude-swap was not found on this machine. Install it to see Claude account usage here.', style: Theme.of(context).textTheme.bodySmall),
      ));
    }

    // Every other agent: one section each, in the order the machine lists
    // its agents. Codex has its own key; the rest are under `providers`.
    final others = a['providers'] as Map<String, dynamic>? ?? const {};
    final single = <String, Map<String, dynamic>>{
      'codex': ?codex,
      for (final e in others.entries)
        if (e.value is Map<String, dynamic>) e.key: e.value as Map<String, dynamic>,
    };
    final order = client.providers.keys.toList();
    int rank(String id) => order.contains(id) ? order.indexOf(id) : order.length + providerRank(id);
    final ids = single.keys.toList()..sort((x, y) => rank(x).compareTo(rank(y)));
    for (final id in ids) {
      final acct = single[id]!;
      final info = client.provider(id);
      final rl = acct['rate_limits'] as Map<String, dynamic>?;
      final live = acct['source'] == 'live';
      final windows = <(String, Map<String, dynamic>)>[
        if (rl?['primary'] is Map) ('${((rl!['primary'] as Map)['window_minutes'] as num? ?? 300) ~/ 60}h', limitWindow(rl['primary'] as Map<String, dynamic>)),
        if (rl?['secondary'] is Map) ('${((rl!['secondary'] as Map)['window_minutes'] as num? ?? 10080) ~/ 1440}d', limitWindow(rl['secondary'] as Map<String, dynamic>)),
        for (final l in acct['limits'] as List? ?? const [])
          if (l is Map<String, dynamic>) (l['label'] as String? ?? '', limitWindow(l)),
      ];
      // Figures from files whose every window has since reset say nothing
      // about now: one line says so, in place of bars at zero.
      final allExpired = windows.isNotEmpty && windows.every((w) => w.$2['expired'] == true);
      final seen = DateTime.tryParse(acct['seen_at'] as String? ?? '');
      final plan = (acct['plan'] as String?) ?? (rl?['plan'] as String?) ?? '';
      final liveError = acct['live_error'] as String? ?? '';
      rows.add(_AgentHeader(info: info, detail: freshness(acct), busy: acct['refreshing'] == true));
      rows.add(_AccountCard(
        key: ValueKey('acct-$id'),
        title: acct['email'] as String? ?? info.label,
        subtitle: plan.isEmpty ? '' : '$plan plan',
        active: true,
        status: '',
        windows: allExpired ? const [] : windows,
        stale: allExpired && !live ? 'No current figures.${seen != null && seen.year > 1 ? ' Last seen on this machine ${relAgo(seen)}.' : ''}' : '',
        stats: [
          for (final st in acct['stats'] as List? ?? const [])
            if (st is Map<String, dynamic>) (st['label'] as String? ?? '', st['value'] as String? ?? '', st['detail'] as String? ?? ''),
        ],
        note: acct['note'] as String? ?? '',
        error: liveError.isEmpty ? '' : 'Could not refresh: $liveError',
      ));
    }
    return SafeArea(
      child: ListView(
        physics: const AlwaysScrollableScrollPhysics(),
        children: [
          ...rows,
          Padding(
            padding: const EdgeInsets.all(16),
            child: Text(
              'Claude figures are claude-swap\'s. For the other agents the machine asks each tool\'s own CLI when this page is opened and keeps the answer for a few minutes; "from files" means what the tool left on the machine is all there is. Pull down to ask again.',
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
        ],
      ),
    );
  }
}

/// How current an agent's figures are, for its section header: asked for
/// just now ("live"), or read from what the tool left on the machine.
String freshness(Map<String, dynamic> acct) {
  final asOf = DateTime.tryParse(acct['as_of'] as String? ?? '');
  final when = asOf != null && asOf.year > 1 ? ' · ${relAgo(asOf)}' : '';
  return switch (acct['source']) {
    'live' => 'live$when',
    'files' => 'from files$when',
    _ => '', // a daemon from before the label
  };
}

/// One agent's section heading: its colour and name, and on the right how
/// current its figures are, with a spinner while the machine is asking.
class _AgentHeader extends StatelessWidget {
  const _AgentHeader({required this.info, required this.detail, this.busy = false});
  final ProviderInfo info;
  final String detail;
  final bool busy;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      key: ValueKey('acct-header-${info.id}'),
      padding: const EdgeInsets.fromLTRB(16, 18, 16, 4),
      child: Row(children: [
        Container(width: 10, height: 10, decoration: BoxDecoration(color: info.color, shape: BoxShape.circle)),
        const SizedBox(width: 8),
        Expanded(child: Text(info.product, style: theme.textTheme.titleMedium?.copyWith(fontWeight: FontWeight.w700), overflow: TextOverflow.ellipsis)),
        if (busy) const Padding(padding: EdgeInsets.only(right: 8), child: SizedBox(key: ValueKey('acct-refreshing'), width: 12, height: 12, child: CircularProgressIndicator(strokeWidth: 2))),
        if (detail.isNotEmpty) Text(detail, style: theme.textTheme.labelSmall?.copyWith(color: theme.colorScheme.onSurfaceVariant)),
      ]),
    );
  }
}

/// A usage window or limit of an agent's account, in the shape a usage bar
/// takes. Figures read from files are as old as the session that wrote
/// them: once the window's reset time has passed, what was used then no
/// longer counts, so there is no bar, only when it reset.
Map<String, dynamic> limitWindow(Map<String, dynamic> w, {DateTime? now}) {
  final at = DateTime.tryParse('${w['resets_at'] ?? ''}');
  final known = at != null && at.year > 1;
  if (known && at.isBefore((now ?? DateTime.now()).subtract(const Duration(minutes: 1)))) {
    return {'expired': true, 'note': 'reset ${relAgo(at)}; nothing newer on this machine'};
  }
  final detail = w['detail'] as String? ?? '';
  return {'pct': w['used_percent'], 'resetsAt': known ? w['resets_at'] : null, if (detail.isNotEmpty) 'detail': detail};
}

class _AccountCard extends StatelessWidget {
  const _AccountCard({super.key, required this.title, required this.subtitle, required this.active, required this.status, required this.windows, this.stats = const [], this.note = '', this.stale = '', this.error = ''});
  final String title, subtitle, status;
  final bool active;
  final List<(String, Map<String, dynamic>)> windows;

  /// Figures without a bar: (label, value, detail).
  final List<(String, String, String)> stats;

  /// What the figures cover, or why there are none.
  final String note;

  /// Said in place of the bars when the figures held are too old to mean
  /// anything.
  final String stale;

  /// Why the machine could not get current figures.
  final String error;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final small = Theme.of(context).textTheme.bodySmall;
    return Card(
      margin: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            if (active) const Padding(padding: EdgeInsets.only(right: 6), child: Icon(Icons.check_circle, size: 16, color: Colors.green)),
            Expanded(child: Text(title, style: const TextStyle(fontWeight: FontWeight.w600), overflow: TextOverflow.ellipsis)),
            if (status.isNotEmpty && status != 'ok') Text(status, style: TextStyle(color: cs.error, fontSize: 12)),
          ]),
          if (subtitle.isNotEmpty) Text(subtitle, style: small),
          const SizedBox(height: 8),
          if (stale.isNotEmpty) Padding(padding: const EdgeInsets.only(bottom: 6), child: Text(stale, style: small?.copyWith(color: cs.onSurfaceVariant))),
          for (final (label, w) in windows) _bar(context, label, w),
          for (final (label, value, detail) in stats)
            Padding(
              padding: const EdgeInsets.only(bottom: 6),
              child: Row(crossAxisAlignment: CrossAxisAlignment.baseline, textBaseline: TextBaseline.alphabetic, children: [
                Expanded(child: Text(detail.isEmpty ? label : '$label · $detail', style: Theme.of(context).textTheme.labelMedium)),
                const SizedBox(width: 8),
                Text(value, style: const TextStyle(fontWeight: FontWeight.w600)),
              ]),
            ),
          if (note.isNotEmpty) Text(note, style: small?.copyWith(color: cs.onSurfaceVariant)),
          if (error.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 4), child: Text(error, style: small?.copyWith(color: cs.error))),
        ]),
      ),
    );
  }

  Widget _bar(BuildContext context, String label, Map<String, dynamic> w) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.labelSmall?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    // A short label ("5h") sits beside the bar; a name sits above it.
    final beside = label.length <= 5;
    if (w['expired'] == true) {
      // No bar: the figure is from before the window reset.
      return Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: Row(crossAxisAlignment: CrossAxisAlignment.baseline, textBaseline: TextBaseline.alphabetic, children: [
          SizedBox(width: beside ? 56 : null, child: Text(beside ? label : '$label  ', style: theme.textTheme.labelMedium)),
          Expanded(child: Text(resetText(w), style: muted)),
        ]),
      );
    }
    final pct = ((w['pct'] as num?) ?? 0).toDouble().clamp(0, 100);
    final color = pct >= 90 ? crimsonBright : (pct >= 70 ? const Color(0xFFFFB020) : const Color(0xFF3DDC84));
    final under = [if (w['detail'] is String) w['detail'] as String, if (resetText(w).isNotEmpty) resetText(w)].join(' · ');
    final bar = [
      Expanded(child: ClipRRect(borderRadius: BorderRadius.circular(4), child: LinearProgressIndicator(value: pct / 100, minHeight: 8, color: color))),
      const SizedBox(width: 8),
      SizedBox(width: 40, child: Text('${pct.toStringAsFixed(0)}%', textAlign: TextAlign.right, style: theme.textTheme.labelSmall)),
    ];
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        if (!beside) Padding(padding: const EdgeInsets.only(bottom: 3), child: Text(label, style: theme.textTheme.labelMedium)),
        Row(children: [if (beside) SizedBox(width: 56, child: Text(label, style: theme.textTheme.labelMedium)), ...bar]),
        if (under.isNotEmpty) Padding(padding: EdgeInsets.only(left: beside ? 56 : 0, top: 2), child: Text(under, style: muted)),
      ]),
    );
  }
}

/// Text under a usage bar describing when the window resets.
///
/// Prefers `resetsAt`, which the app can count down live, over the
/// `countdown` string cswap froze when it wrote its cache. The clock time is
/// appended when the provider gives one so "in 4h 49m" reads as "at 22:10".
String resetText(Map<String, dynamic> w) {
  if (w['note'] is String) return w['note'] as String;
  final at = DateTime.tryParse('${w['resetsAt'] ?? ''}');
  final clock = w['clock'] as String?;
  String when;
  if (at != null) {
    final rel = relIn(at);
    when = rel == 'now' ? 'reset due now' : 'resets $rel';
  } else if (w['countdown'] != null) {
    when = 'resets in ${w['countdown']}';
  } else {
    return '';
  }
  return clock != null && clock.isNotEmpty ? '$when · $clock' : when;
}
