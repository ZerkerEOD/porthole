import 'package:flutter/material.dart';

/// What sessions of one agent CLI support. The daemon reports these in
/// `hello.providers`; a capability it does not mention is off.
class ProviderCaps {
  const ProviderCaps({
    this.hooks = false,
    this.approvals = false,
    this.questions = false,
    this.modes = const [],
    this.modeSwitch = false,
    this.queue = false,
    this.bang = false,
    this.subagents = false,
    this.images = false,
    this.efforts = const [],
    this.modelSwitch = false,
    this.effortSwitch = false,
    this.switchPersists = false,
  });

  ProviderCaps.fromJson(Map<String, dynamic> j)
      : hooks = j['hooks'] == true,
        approvals = j['approvals'] == true,
        questions = j['questions'] == true,
        modes = [for (final m in (j['modes'] as List? ?? const [])) if (m is String) m],
        modeSwitch = j['mode_switch'] == true,
        queue = j['queue'] == true,
        bang = j['bang'] == true,
        subagents = j['subagents'] == true,
        images = j['images'] == true,
        efforts = [for (final e in (j['efforts'] as List? ?? const [])) if (e is String && e.isNotEmpty) e],
        modelSwitch = j['model_switch'] == true,
        effortSwitch = j['effort_switch'] == true,
        switchPersists = j['switch_persists'] == true;

  final bool hooks, approvals, questions, modeSwitch, queue, bang, subagents, images;

  /// The model, or the effort, of a running session can be changed.
  final bool modelSwitch, effortSwitch;

  /// The agent keeps a model or effort changed in a running session as its
  /// default for new sessions too.
  final bool switchPersists;

  /// Permission modes a session can be started in; empty when the CLI has none.
  final List<String> modes;

  /// Reasoning efforts a session can be started with, lowest first; empty
  /// when the CLI has no such setting.
  final List<String> efforts;
}

/// One model a session can be started with.
class ModelInfo {
  const ModelInfo({required this.id, this.label = '', this.group = '', this.efforts = const []});

  static ModelInfo? fromJson(Object? j) {
    if (j is! Map<String, dynamic>) return null;
    final id = j['id'];
    if (id is! String || id.isEmpty) return null;
    return ModelInfo(
      id: id,
      label: j['label'] as String? ?? '',
      group: j['group'] as String? ?? '',
      efforts: [for (final e in (j['efforts'] as List? ?? const [])) if (e is String && e.isNotEmpty) e],
    );
  }

  /// What the agent's model flag takes.
  final String id, label;

  /// What the model is listed under when the agent fronts several services:
  /// the name of the service that runs it. Empty for an agent with one.
  final String group;

  /// The efforts this model takes, when they differ from the agent's own.
  final List<String> efforts;

  String get display => label.isEmpty ? id : label;
}

/// One agent CLI as the app presents it.
class ProviderInfo {
  const ProviderInfo({
    required this.id,
    required this.label,
    required this.color,
    String? product,
    this.enabled = true,
    this.installed = true,
    this.caps = const ProviderCaps(),
    this.models = const [],
    this.known = true,
    this.base,
  }) : product = product ?? label;

  /// The value of `Session.provider` and the prefix of session keys.
  final String id;

  /// Short name for badges, filters and "Message …" ("Claude").
  final String label;

  /// The product's own name, where the user picks what to start ("Claude Code").
  final String product;

  final Color color;

  /// Enabled in the daemon's configuration, and its binary found there.
  final bool enabled, installed;

  final ProviderCaps caps;

  /// The models the daemon offers for a new session; empty when it cannot
  /// say, and then there is nothing to choose.
  final List<ModelInfo> models;

  /// False for a provider this build has no entry for.
  final bool known;

  /// For an agent the owner defined on the machine, the id of the built-in
  /// agent whose CLI it runs: Claude Code started from another home, against
  /// a model server of the owner's, has `claude` here.
  final String? base;

  /// The built-in agent whose sessions these behave like: [base], or the
  /// agent itself.
  String get family => base ?? id;

  /// Whether a session of this provider can be started on the daemon.
  bool get canStart => enabled && installed;

  ProviderInfo copyWith({String? label, bool? enabled, bool? installed, ProviderCaps? caps, List<ModelInfo>? models}) => ProviderInfo(
        id: id,
        label: label ?? this.label,
        // A daemon may know a better short label; the product name is ours.
        product: product,
        color: color,
        enabled: enabled ?? this.enabled,
        installed: installed ?? this.installed,
        caps: caps ?? this.caps,
        models: models ?? this.models,
        known: known,
        base: base,
      );
}

/// A colour as a daemon writes it, `#RRGGBB`; null for anything else.
Color? parseHexColor(Object? v) {
  if (v is! String || !RegExp(r'^#[0-9a-fA-F]{6}$').hasMatch(v)) return null;
  return Color(0xFF000000 | int.parse(v.substring(1), radix: 16));
}

/// The agents this build knows by name, in the order they are offered. The
/// capabilities here are what a daemon from before `hello.providers` gave
/// each one; a newer daemon's own list replaces them.
const builtinProviders = <ProviderInfo>[
  ProviderInfo(
    id: 'claude',
    label: 'Claude',
    product: 'Claude Code',
    color: Color(0xFFD97757),
    caps: ProviderCaps(hooks: true, approvals: true, questions: true, modes: ['default', 'plan', 'acceptEdits', 'auto'], modeSwitch: true, queue: true, bang: true, subagents: true, images: true),
  ),
  ProviderInfo(id: 'codex', label: 'Codex', color: Color(0xFF10A37F), caps: ProviderCaps(hooks: true)),
  // A daemon that has these two always says what they can do, so the
  // entries here only give them a name and a colour.
  ProviderInfo(id: 'antigravity', label: 'Antigravity', color: Color(0xFFA78BFA)),
  ProviderInfo(id: 'copilot', label: 'Copilot', color: Color(0xFFE3B341)),
  ProviderInfo(id: 'opencode', label: 'OpenCode', color: Color(0xFF38BDF8)),
];

/// The providers a daemon from before `hello.providers` handles.
const legacyProviderIds = ['claude', 'codex'];

ProviderInfo? _builtin(String id) {
  for (final p in builtinProviders) {
    if (p.id == id) return p;
  }
  return null;
}

/// The entry for [id] when no daemon has described it: the built-in one, or
/// for an id this build has never heard of a neutral entry that shows the id
/// itself and offers nothing beyond what every session has.
ProviderInfo providerFallback(String id) {
  final b = _builtin(id);
  if (b != null) return b;
  final name = id.isEmpty ? 'Agent' : id[0].toUpperCase() + id.substring(1);
  return ProviderInfo(id: id, label: name, color: const Color(0xFF9AA0A6), known: false);
}

/// Position of a provider among the built-in ones; unknown ids sort last.
int providerRank(String id) {
  final i = builtinProviders.indexWhere((p) => p.id == id);
  return i < 0 ? builtinProviders.length : i;
}

/// Parses `hello.providers`, keeping the daemon's order. With a daemon that
/// sends none, the two providers such a daemon has are built from
/// `hello.features` (a missing switch counts as on, as it always did).
Map<String, ProviderInfo> providersFromHello(Map<String, dynamic> hello) {
  final out = <String, ProviderInfo>{};
  final list = hello['providers'];
  if (list is List && list.isNotEmpty) {
    for (final e in list) {
      if (e is! Map<String, dynamic>) continue;
      final id = e['id'] as String? ?? '';
      if (id.isEmpty) continue;
      final label = e['label'] as String?;
      final base = e['base'] as String?;
      if (base != null && base.isNotEmpty && _builtin(id) == null) {
        // An agent of the owner's: its name and colour are the owner's, and
        // without a colour it has its base's, since that is the CLI it is.
        final name = label != null && label.isNotEmpty ? label : providerFallback(id).label;
        out[id] = ProviderInfo(
          id: id,
          label: name,
          color: parseHexColor(e['color']) ?? providerFallback(base).color,
          base: base,
          enabled: e['enabled'] != false,
          installed: e['installed'] != false,
          caps: ProviderCaps.fromJson(e['caps'] as Map<String, dynamic>? ?? const {}),
          models: [for (final m in (e['models'] as List? ?? const [])) ?ModelInfo.fromJson(m)],
        );
        continue;
      }
      out[id] = providerFallback(id).copyWith(
        label: label != null && label.isNotEmpty ? label : null,
        enabled: e['enabled'] != false,
        installed: e['installed'] != false,
        caps: ProviderCaps.fromJson(e['caps'] as Map<String, dynamic>? ?? const {}),
        models: [for (final m in (e['models'] as List? ?? const [])) ?ModelInfo.fromJson(m)],
      );
    }
    return out;
  }
  final features = hello['features'] as Map<String, dynamic>? ?? const {};
  for (final id in legacyProviderIds) {
    out[id] = providerFallback(id).copyWith(enabled: features[id] != false);
  }
  return out;
}

/// The small coloured label that names a session's agent.
Widget providerBadge(BuildContext context, ProviderInfo p) {
  return Container(
    padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
    decoration: BoxDecoration(color: p.color.withValues(alpha: 0.18), borderRadius: BorderRadius.circular(6)),
    child: Text(p.label, style: TextStyle(fontSize: 11, fontWeight: FontWeight.w600, color: p.color)),
  );
}

/// Models in the order they are listed, cut into runs of the same
/// [ModelInfo.group]: the service each run of models belongs to, or an
/// empty name for an agent that has one service only. A list that is not
/// grouped comes back as one run.
List<(String, List<ModelInfo>)> modelGroups(List<ModelInfo> models) {
  final out = <(String, List<ModelInfo>)>[];
  final at = <String, int>{};
  for (final m in models) {
    final i = at[m.group];
    if (i == null) {
      at[m.group] = out.length;
      out.add((m.group, [m]));
    } else {
      out[i].$2.add(m);
    }
  }
  return out;
}
