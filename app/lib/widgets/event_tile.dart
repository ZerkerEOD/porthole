import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:provider/provider.dart';

import '../client.dart';
import '../files.dart';
import '../models.dart';
import '../prefs.dart';
import 'files.dart';
import 'images.dart';

/// How a shell block from the chat is run: typed into the session as
/// `!command`, or in a tmux window of its own next to the session.
enum RunMode { bang, window }

/// One chat row. Tool uses and their results are paired by the caller.
class EventTile extends StatelessWidget {
  const EventTile({super.key, required this.event, this.result, this.showThinking = false, this.onRun, this.canBang = false, this.bangBlockedReason, this.client, this.sessionKey});
  final Event event;
  final Event? result;
  final bool showThinking;

  /// The session's machine and key, for images the assistant names by
  /// path; without them such images show as their path.
  final DaemonClient? client;
  final String? sessionKey;

  /// Runs a shell block from an assistant message; null hides the run
  /// actions (read-only views such as a subagent's transcript).
  final void Function(String command, RunMode mode)? onRun;

  /// The session is at its prompt, so a `!` command can be typed now.
  final bool canBang;

  /// Why Run with ! is unavailable even though the session could take it
  /// (messages queued ahead of it); tapping the action shows this.
  final String? bangBlockedReason;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    switch (event.type) {
      case 'user':
        return Align(
          alignment: Alignment.centerRight,
          child: Container(
            constraints: BoxConstraints(maxWidth: MediaQuery.of(context).size.width * 0.86),
            margin: userBubbleMargin,
            padding: userBubblePadding,
            decoration: userBubbleDecoration(cs),
            child: _userContent(cs),
          ),
        );
      case 'assistant.text':
        final bare = bareImagePaths(event.text);
        // Other files the reply names by path get a tile each, where the
        // machine can serve them.
        final c = client, k = sessionKey;
        final files = c != null && k != null && c.filesHttp ? bareFilePaths(event.text) : const <String>[];
        return Padding(
          padding: const EdgeInsets.fromLTRB(12, 6, 12, 6),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            if (event.sidechain) _chip(context, 'subagent', cs.tertiary),
            GptMarkdown(
              event.text,
              style: Theme.of(context).textTheme.bodyMedium,
              codeBuilder: (context, name, code, closed) => CodeBlockView(lang: name, code: code, onRun: closed ? onRun : null, canBang: canBang, bangBlockedReason: bangBlockedReason),
              imageBuilder: (context, url, width, height) => _markdownImage(url),
              onLinkTap: (url, _) => openLink(context, url, client: c, sessionKey: k),
            ),
            if (bare.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Wrap(spacing: 6, runSpacing: 6, children: [for (final p in bare) _markdownImage(p)]),
              ),
            if (files.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: FileTiles(client: c!, sessionKey: k!, paths: files)),
            if (event.truncated) _truncNote(context),
          ]),
        );
      case 'assistant.thinking':
        if (!showThinking || event.text.trim().isEmpty) return const SizedBox.shrink();
        return _Collapsible(
          icon: Icons.psychology_outlined,
          title: 'Thinking',
          color: cs.outline,
          child: Text(event.text, style: TextStyle(color: cs.onSurfaceVariant, fontStyle: FontStyle.italic, fontSize: 13)),
        );
      case 'command':
        return CommandBlock(event: event);
      case 'tool.use':
        if (event.tool?.isQuestion ?? false) return _QuestionTile(use: event, result: result);
        return _ToolCard(use: event, result: result);
      case 'tool.result':
        return const SizedBox.shrink(); // rendered inside its tool card
      case 'status':
        return const SizedBox.shrink();
      case 'compact':
        return _divider(context, 'Context compacted');
      case 'model_switch':
        return _divider(context, 'Model: ${event.model}');
      case 'system':
        return Padding(
          padding: const EdgeInsets.fromLTRB(12, 4, 12, 4),
          child: Row(children: [
            Icon(event.level == 'error' ? Icons.error_outline : Icons.info_outline, size: 16, color: event.level == 'error' ? cs.error : cs.outline),
            const SizedBox(width: 6),
            Expanded(child: Text(event.text, style: TextStyle(color: event.level == 'error' ? cs.error : cs.onSurfaceVariant, fontSize: 12))),
          ]),
        );
      default:
        return const SizedBox.shrink();
    }
  }

  /// A person's message: images first (those in the transcript, then the
  /// ones the message names as attached, fetched from the machine), then
  /// the text.
  Widget _userContent(ColorScheme cs) {
    final c = client;
    final k = sessionKey;
    final parts = c != null && k != null ? splitAttachments(event.text) : (text: event.text, images: const <String>[], files: const <String>[]);
    if (event.images.isEmpty && parts.images.isEmpty && parts.files.isEmpty) return SelectableText(event.text, style: TextStyle(color: cs.onPrimaryContainer));
    return Column(crossAxisAlignment: CrossAxisAlignment.end, mainAxisSize: MainAxisSize.min, children: [
      if (event.images.isNotEmpty) EventImages(images: event.images),
      if (parts.images.isNotEmpty) AttachedImages(client: c!, sessionKey: k!, paths: parts.images),
      if (parts.files.isNotEmpty) FileTiles(client: c!, sessionKey: k!, paths: parts.files, showUnavailable: true),
      if (parts.text.trim().isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: SelectableText(parts.text, style: TextStyle(color: cs.onPrimaryContainer))),
    ]);
  }

  /// An image from assistant markdown: a local path is fetched from the
  /// session's machine, an https address loaded directly, anything else shown
  /// as text.
  Widget _markdownImage(String url) {
    final c = client;
    final k = sessionKey;
    if (isImagePath(url) && c != null && k != null) {
      return ConstrainedBox(constraints: const BoxConstraints(maxHeight: thumbMaxHeight, maxWidth: 280), child: RemoteImage(client: c, sessionKey: k, path: url));
    }
    if (url.startsWith('https://')) {
      return ConstrainedBox(
        constraints: const BoxConstraints(maxHeight: thumbMaxHeight, maxWidth: 280),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(10),
          child: Image.network(url, fit: BoxFit.contain, errorBuilder: (_, _, _) => Text(url, style: const TextStyle(fontFamily: 'monospace', fontSize: 12))),
        ),
      );
    }
    return Text(url, style: const TextStyle(fontFamily: 'monospace', fontSize: 12));
  }

  Widget _divider(BuildContext context, String t) => Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        child: Row(children: [const Expanded(child: Divider()), Padding(padding: const EdgeInsets.symmetric(horizontal: 8), child: Text(t, style: Theme.of(context).textTheme.labelSmall)), const Expanded(child: Divider())]),
      );
}

const userBubbleMargin = EdgeInsets.fromLTRB(48, 6, 12, 6);
const userBubblePadding = EdgeInsets.symmetric(horizontal: 14, vertical: 10);
BoxDecoration userBubbleDecoration(ColorScheme cs) => BoxDecoration(color: cs.primaryContainer, borderRadius: BorderRadius.circular(16));

/// A message on its way into the session that the transcript does not
/// have yet: shaped like the person's own bubble, faded, with a one-line
/// [label] under it. Tapping the label calls [onLabelTap] when set;
/// [actions] go under the label (Retry, Dismiss).
class PendingBubble extends StatelessWidget {
  const PendingBubble({super.key, required this.text, required this.label, this.error = false, this.onLabelTap, this.actions = const [], this.client, this.sessionKey});
  final String text;
  final String label;
  final bool error;
  final VoidCallback? onLabelTap;
  final List<Widget> actions;

  /// With these, an image the message names as attached shows as a picture.
  final DaemonClient? client;
  final String? sessionKey;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final caption = Theme.of(context).textTheme.labelSmall?.copyWith(color: error ? cs.error : cs.onSurfaceVariant);
    final labelText = Text(label, maxLines: 1, overflow: TextOverflow.ellipsis, style: caption);
    final c = client;
    final k = sessionKey;
    final parts = c != null && k != null ? splitAttachments(text) : (text: text, images: const <String>[], files: const <String>[]);
    return Column(crossAxisAlignment: CrossAxisAlignment.end, mainAxisSize: MainAxisSize.min, children: [
      Align(
        alignment: Alignment.centerRight,
        child: Opacity(
          opacity: 0.6,
          child: Container(
            constraints: BoxConstraints(maxWidth: MediaQuery.of(context).size.width * 0.86),
            margin: userBubbleMargin.copyWith(bottom: 2),
            padding: userBubblePadding,
            decoration: userBubbleDecoration(cs),
            child: parts.images.isEmpty && parts.files.isEmpty
                ? Text(text, style: TextStyle(color: cs.onPrimaryContainer))
                : Column(crossAxisAlignment: CrossAxisAlignment.end, mainAxisSize: MainAxisSize.min, children: [
                    if (parts.images.isNotEmpty) AttachedImages(client: c!, sessionKey: k!, paths: parts.images),
                    // Names only: the file is on its way, not there to open yet.
                    for (final f in parts.files)
                      Row(mainAxisSize: MainAxisSize.min, children: [
                        Icon(fileIcon(fileKind(f)), size: 16, color: cs.onPrimaryContainer),
                        const SizedBox(width: 6),
                        Flexible(child: Text(fileName(f), maxLines: 1, overflow: TextOverflow.ellipsis, style: TextStyle(color: cs.onPrimaryContainer, fontSize: 13))),
                      ]),
                    if (parts.text.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: Text(parts.text, style: TextStyle(color: cs.onPrimaryContainer))),
                  ]),
          ),
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(48, 0, 16, 6),
        child: onLabelTap == null ? labelText : InkWell(onTap: onLabelTap, child: labelText),
      ),
      if (actions.isNotEmpty) Padding(padding: const EdgeInsets.fromLTRB(48, 0, 8, 6), child: Wrap(spacing: 4, children: actions)),
    ]);
  }
}

Widget _chip(BuildContext context, String t, Color c) => Container(
      margin: const EdgeInsets.only(bottom: 4),
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
      decoration: BoxDecoration(border: Border.all(color: c), borderRadius: BorderRadius.circular(8)),
      child: Text(t, style: TextStyle(fontSize: 10, color: c)),
    );

Widget _truncNote(BuildContext context) => Text('(truncated; full text on the machine)', style: Theme.of(context).textTheme.labelSmall);

class _Collapsible extends StatefulWidget {
  const _Collapsible({required this.icon, required this.title, required this.child, this.color, this.trailing});
  final IconData icon;
  final String title;
  final Widget child;
  final Color? color;
  final Widget? trailing;
  @override
  State<_Collapsible> createState() => _CollapsibleState();
}

class _CollapsibleState extends State<_Collapsible> {
  bool _open = false;
  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return Container(
      margin: const EdgeInsets.fromLTRB(12, 4, 12, 4),
      decoration: BoxDecoration(color: cs.surfaceContainerHigh, borderRadius: BorderRadius.circular(10)),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        InkWell(
          borderRadius: BorderRadius.circular(10),
          onTap: () => setState(() => _open = !_open),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
            child: Row(children: [
              Icon(widget.icon, size: 16, color: widget.color ?? cs.primary),
              const SizedBox(width: 8),
              Expanded(child: Text(widget.title, maxLines: 1, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 13, fontFamily: 'monospace'))),
              if (widget.trailing != null) widget.trailing!,
              Icon(_open ? Icons.expand_less : Icons.expand_more, size: 18),
            ]),
          ),
        ),
        if (_open) Padding(padding: const EdgeInsets.fromLTRB(10, 0, 10, 10), child: widget.child),
      ]),
    );
  }
}

/// A question the session asked, with the picked answer once it is in.
class _QuestionTile extends StatelessWidget {
  const _QuestionTile({required this.use, this.result});
  final Event use;
  final Event? result;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final q = PendingQuestion.fromToolUse(use.tool!);
    final r = result;
    final answers = r == null ? const <(String, String)>[] : parseQuestionAnswers(r.text);
    return Container(
      margin: const EdgeInsets.fromLTRB(12, 4, 12, 4),
      padding: const EdgeInsets.fromLTRB(10, 8, 10, 10),
      decoration: BoxDecoration(color: cs.surfaceContainerHigh, borderRadius: BorderRadius.circular(10)),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Icon(Icons.help_outline, size: 16, color: cs.primary),
          const SizedBox(width: 8),
          const Expanded(child: Text('Question', style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600))),
          if (r == null)
            const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2))
          else
            Icon(r.isError ? Icons.error_outline : Icons.check, size: 16, color: r.isError ? cs.error : Colors.green),
        ]),
        for (final spec in q.questions)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              if (spec.header.isNotEmpty) _chip(context, spec.header, cs.primary),
              Text(spec.question, style: const TextStyle(fontSize: 13)),
            ]),
          ),
        if (r != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              answers.isEmpty ? 'Answered' : 'Answered: ${answers.map((a) => a.$2).join(', ')}',
              style: TextStyle(fontSize: 13, color: cs.onSurfaceVariant, fontStyle: FontStyle.italic),
            ),
          ),
      ]),
    );
  }
}

class _ToolCard extends StatelessWidget {
  const _ToolCard({required this.use, this.result});
  final Event use;
  final Event? result;

  String _summary() {
    final t = use.tool;
    if (t == null) return '';
    final i = t.input;
    if (i is Map) {
      // Agents name the same arguments differently ("command", "CommandLine",
      // "file_path", "Path"), so keys are compared without case.
      final byKey = {for (final e in i.entries) '${e.key}'.toLowerCase(): e.value};
      for (final k in ['command', 'commandline', 'file_path', 'path', 'pattern', 'query', 'url', 'description', 'prompt', 'code', 'id']) {
        final v = byKey[k];
        if (v is String && v.isNotEmpty) return v;
      }
      if (i['command'] is List) return (i['command'] as List).join(' ');
    }
    return '';
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final name = use.tool?.name ?? 'tool';
    final sum = _summary().split('\n').first;
    final done = result != null;
    final err = result?.isError ?? false;
    Widget trailing = done
        ? Icon(err ? Icons.error_outline : Icons.check, size: 16, color: err ? cs.error : Colors.green)
        : const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2));
    String input;
    try {
      input = const JsonEncoder.withIndent('  ').convert(use.tool?.input);
    } catch (_) {
      input = '${use.tool?.input}';
    }
    final images = result?.images ?? const <EventImage>[];
    final card = _Collapsible(
      icon: _iconFor(name),
      title: sum.isNotEmpty ? '$name  $sum' : name,
      color: err ? cs.error : null,
      trailing: Padding(padding: const EdgeInsets.only(right: 6), child: trailing),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        _mono(context, input, maxLines: 20),
        if (done) ...[
          const SizedBox(height: 6),
          Row(children: [
            Text('Result', style: Theme.of(context).textTheme.labelSmall),
            const Spacer(),
            IconButton(visualDensity: VisualDensity.compact, iconSize: 16, icon: const Icon(Icons.copy), onPressed: () => Clipboard.setData(ClipboardData(text: result!.text))),
          ]),
          _mono(context, result!.text, maxLines: 40),
          if (result!.truncated) _truncNote(context),
        ],
      ]),
    );
    if (images.isEmpty) return card;
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      card,
      Padding(padding: const EdgeInsets.fromLTRB(12, 0, 12, 4), child: EventImages(images: images)),
    ]);
  }

  static IconData _iconFor(String n) {
    switch (n) {
      case 'Bash':
      case 'bash':
      case 'shell':
      case 'execute':
      case 'run_command':
        return Icons.terminal;
      case 'Read':
      case 'read':
      case 'read_file':
      case 'view_file':
      case 'view':
        return Icons.description_outlined;
      case 'Edit':
      case 'Write':
      case 'edit':
      case 'write':
      case 'patch':
      case 'apply_patch':
      case 'edit_file':
      case 'write_file':
      case 'write_to_file':
      case 'replace_file_content':
      case 'multi_replace_file_content':
        return Icons.edit_outlined;
      case 'Grep':
      case 'Glob':
      case 'grep':
      case 'glob':
      case 'list':
      case 'grep_search':
      case 'find_by_name':
      case 'list_dir':
        return Icons.search;
      case 'WebSearch':
      case 'WebFetch':
      case 'webfetch':
      case 'websearch':
      case 'web_search':
      case 'search_web':
      case 'read_url_content':
        return Icons.public;
      case 'Agent':
      case 'task':
      case 'subagent':
      case 'invoke_subagent':
      case 'browser_subagent':
        return Icons.smart_toy_outlined;
      default:
        return Icons.build_outlined;
    }
  }

  Widget _mono(BuildContext context, String s, {int maxLines = 30}) {
    final lines = s.split('\n');
    final clipped = lines.length > maxLines ? '${lines.take(maxLines).join('\n')}\n… (${lines.length - maxLines} more lines)' : s;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(8),
      decoration: BoxDecoration(color: Theme.of(context).colorScheme.surfaceContainerLowest, borderRadius: BorderRadius.circular(6)),
      child: SelectableText(clipped, style: const TextStyle(fontFamily: 'monospace', fontSize: 12)),
    );
  }
}

/// The output of a `!` or slash command the session ran, as a terminal
/// block: the command, stdout, then stderr in the error colour.
class CommandBlock extends StatefulWidget {
  const CommandBlock({super.key, required this.event});
  final Event event;

  /// Lines shown before the block collapses.
  static const maxLines = 20;

  @override
  State<CommandBlock> createState() => _CommandBlockState();
}

class _CommandBlockState extends State<CommandBlock> {
  bool _all = false;

  static List<String> _lines(Object? v) {
    final s = (v is String ? v : '').replaceAll('\r', '').replaceFirst(RegExp(r'\n+$'), '');
    return s.isEmpty ? const [] : s.split('\n');
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final meta = widget.event.meta ?? const {};
    final command = widget.event.text.trim();
    final out = _lines(meta['stdout']);
    final err = _lines(meta['stderr']);
    final total = out.length + err.length;
    final collapse = total > CommandBlock.maxLines && !_all;
    final shownOut = collapse ? out.take(CommandBlock.maxLines).toList() : out;
    final shownErr = collapse ? err.take(CommandBlock.maxLines - shownOut.length).toList() : err;
    final source = switch (meta['source']) {
      'bang' => 'ran with !',
      'slash' => 'slash command',
      _ => '',
    };
    const mono = TextStyle(fontFamily: 'monospace', fontSize: 12);
    return Container(
      margin: const EdgeInsets.fromLTRB(12, 4, 12, 4),
      padding: const EdgeInsets.fromLTRB(10, 8, 10, 8),
      decoration: BoxDecoration(
        color: cs.surfaceContainerLowest,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: cs.outlineVariant),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: command.isEmpty
                    ? Text('Command output', style: Theme.of(context).textTheme.labelMedium)
                    : SelectableText('\$ $command', style: mono.copyWith(fontWeight: FontWeight.w600)),
              ),
              if (source.isNotEmpty) Padding(padding: const EdgeInsets.only(left: 8), child: _chip(context, source, cs.outline)),
            ],
          ),
          if (shownOut.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: SelectableText(shownOut.join('\n'), style: mono),
            ),
          if (shownErr.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: SelectableText(shownErr.join('\n'), style: mono.copyWith(color: cs.error)),
            ),
          if (total == 0)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text('(no output)', style: Theme.of(context).textTheme.labelSmall),
            ),
          if (total > CommandBlock.maxLines)
            TextButton(
              style: TextButton.styleFrom(padding: EdgeInsets.zero, minimumSize: const Size(0, 32), visualDensity: VisualDensity.compact),
              onPressed: () => setState(() => _all = !_all),
              child: Text(_all ? 'Show less' : 'Show all $total lines'),
            ),
        ],
      ),
    );
  }
}

/// Fence languages that are always shell.
const _shellLangs = {'sh', 'bash', 'zsh', 'fish', 'shell'};

/// Commands that mark an unlabelled block as shell when its first line
/// starts with one. Words that also open ordinary sentences (find, open,
/// which, time) are left out: a block that is not a command must not grow
/// a Run button.
const _shellWords = {
  // shells and their built-ins
  'bash', 'sh', 'zsh', 'fish', 'cd', 'env', 'export', 'echo', 'source', 'exec', 'nohup', 'sudo',
  // files and text
  'ls', 'cat', 'cp', 'mv', 'rm', 'mkdir', 'chmod', 'chown', 'ln', 'grep', 'rg', 'sed', 'awk', 'tar', 'unzip', 'jq',
  // version control and hosts
  'git', 'gh', 'ssh', 'scp', 'rsync', 'curl', 'wget', 'tmux',
  // languages and their tools
  'go', 'npm', 'npx', 'pnpm', 'yarn', 'node', 'bun', 'deno', 'tsc', 'vite', 'flutter', 'dart', 'python', 'python3', 'pip', 'uv', 'pytest',
  'cargo', 'rustc', 'java', 'mvn', 'gradle', 'ruby', 'bundle', 'php', 'composer', 'swift', 'dotnet', 'make',
  // systems and packages
  'systemctl', 'journalctl', 'docker', 'kubectl', 'helm', 'terraform', 'brew', 'apt', 'apt-get', 'pacman', 'dnf', 'yay',
  // services and data
  'psql', 'sqlite3', 'aws', 'gcloud', 'az', 'wrangler', 'supabase', 'sops', 'adb', 'xcrun', 'pod',
  // agents and this tool
  'porthole', 'claude', 'codex', 'agy', 'copilot', 'opencode', 'rafter',
};
const _shellPaths = ['./', '~/', '/'];

final _envAssign = RegExp(r'^[A-Za-z_][A-Za-z0-9_]*=\S*$');

/// True when [line] reads as a command: its first word, after any leading
/// `NAME=value` settings, is a known command or a path.
bool _looksLikeCommand(String line) {
  final words = line.trim().split(RegExp(r'\s+'));
  var i = 0;
  while (i < words.length && _envAssign.hasMatch(words[i])) {
    i++;
  }
  // Settings alone are a line of a config file, not a command.
  if (i >= words.length) return false;
  return _shellWords.contains(words[i]) || _shellPaths.any(words[i].startsWith);
}

/// [text] without the prefix an agent puts before a command it wants the
/// person to run: `! ` (how Claude Code says "type this yourself") or the
/// `$ ` of a prompt. With `$ ` lines only those are kept, as output follows
/// them; with `! ` lines every line loses its mark. Null when no line has
/// a prefix.
String? _unprefixed(String text) {
  final lines = text.split('\n');
  final prompted = [
    for (final line in lines)
      if (line.trimLeft().startsWith(r'$ ')) line.trimLeft().substring(2),
  ];
  if (prompted.isNotEmpty) return prompted.join('\n');
  final first = lines.map((l) => l.trimLeft()).firstWhere((l) => l.isNotEmpty, orElse: () => '');
  if (!first.startsWith('! ')) return null;
  return [
    for (final line in lines)
      line.trimLeft().startsWith('! ') ? line.trimLeft().substring(2) : line,
  ].join('\n');
}

/// The command text of a fenced block when it is shell, or null when it is
/// not. A `$ ` prompt or a leading `! ` is not part of the command. A
/// `console` block keeps only its `$ ` lines (all lines when none has one).
String? shellCommand(String lang, String code) {
  final l = lang.trim().toLowerCase();
  final text = _dedent(code.replaceAll('\r', ''));
  final bare = _unprefixed(text);
  if (l == 'console' || _shellLangs.contains(l)) {
    final cmd = bare ?? text;
    return cmd.trim().isEmpty ? null : cmd;
  }
  if (l.isNotEmpty) return null;
  // Unlabelled: a prefix says it is a command; otherwise the first word does.
  if (bare != null) return bare.trim().isEmpty ? null : bare;
  final first = text.split('\n').map((x) => x.trim()).firstWhere((x) => x.isNotEmpty, orElse: () => '');
  if (first.isEmpty) return null;
  return _looksLikeCommand(first) ? text : null;
}

/// [code] without surrounding blank lines and without the indent every
/// line shares.
String _dedent(String code) {
  final lines = code.split('\n');
  while (lines.isNotEmpty && lines.first.trim().isEmpty) {
    lines.removeAt(0);
  }
  while (lines.isNotEmpty && lines.last.trim().isEmpty) {
    lines.removeLast();
  }
  final indents = [
    for (final l in lines)
      if (l.trim().isNotEmpty) l.length - l.trimLeft().length,
  ];
  final cut = indents.isEmpty ? 0 : indents.reduce((a, b) => a < b ? a : b);
  return [for (final l in lines) l.length >= cut ? l.substring(cut) : l.trimLeft()].join('\n');
}

/// [command] as one line for `!`, its lines joined with ` && `, or null
/// when a line is not a simple command (a continuation, a heredoc or a
/// comment).
String? bangCommand(String command) {
  final lines = [
    for (final l in command.split('\n'))
      if (l.trim().isNotEmpty) l.trim(),
  ];
  if (lines.isEmpty) return null;
  for (final l in lines) {
    if (l.endsWith('\\') || l.contains('<<') || l.startsWith('#')) return null;
    // A line that already ends in an operator or opens a compound command
    // would not survive being joined with "&&".
    if (RegExp(r'(;|&&|\|\||\||&|\{|\bthen|\bdo|\belse)$').hasMatch(l)) return null;
  }
  return lines.join(' && ');
}

/// A fenced code block in an assistant message: monospace, with Copy and,
/// for shell, the two ways to run it.
///
/// Long lines wrap, because much of what agents put in a block is prose (a
/// changelog, a message to send) and reading that sideways on a phone is
/// slow. The wrap button turns it off for every block, for output whose
/// columns must line up; the choice is [ChatPrefs.wrapCode].
class CodeBlockView extends StatelessWidget {
  const CodeBlockView({super.key, required this.lang, required this.code, this.onRun, this.canBang = false, this.bangBlockedReason});
  final String lang;
  final String code;
  final void Function(String command, RunMode mode)? onRun;
  final bool canBang;

  /// Set when Run with ! must wait for something else (messages queued
  /// ahead of it): the action shows as unavailable and a tap explains why.
  final String? bangBlockedReason;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final text = code.replaceFirst(RegExp(r'\n+$'), '');
    final run = onRun;
    final command = run == null ? null : shellCommand(lang, text);
    final bang = command == null ? null : bangCommand(command);
    Widget tool(Key key, IconData icon, String tip, VoidCallback? onTap, {bool dim = false}) => Tooltip(
      message: tip,
      child: IconButton(
        key: key,
        visualDensity: VisualDensity.compact,
        iconSize: 16,
        padding: EdgeInsets.zero,
        constraints: const BoxConstraints(minWidth: 32, minHeight: 32),
        icon: Icon(icon, color: dim ? Theme.of(context).disabledColor : null),
        onPressed: onTap,
      ),
    );
    final blocked = bangBlockedReason;
    // Without the preferences above it (a sheet, a test) blocks wrap and the
    // button has nothing to change, so it is left out.
    final prefs = Provider.of<ChatPrefs?>(context);
    final wrap = prefs?.wrapCode ?? true;
    final body = SelectableText(text, style: const TextStyle(fontFamily: 'monospace', fontSize: 12));
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.symmetric(vertical: 4),
      decoration: BoxDecoration(color: cs.surfaceContainerLowest, borderRadius: BorderRadius.circular(8)),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.only(left: 10),
                  child: Text(lang.trim(), style: Theme.of(context).textTheme.labelSmall?.copyWith(color: cs.outline)),
                ),
              ),
              if (command != null && bang != null && blocked != null)
                tool(
                  const ValueKey('run-bang'),
                  Icons.play_arrow,
                  blocked,
                  () => ScaffoldMessenger.maybeOf(context)?.showSnackBar(SnackBar(content: Text(blocked))),
                  dim: true,
                )
              else if (command != null && bang != null)
                tool(
                  const ValueKey('run-bang'),
                  Icons.play_arrow,
                  canBang ? 'Run with !' : 'The session is busy; use Run in a window',
                  canBang ? () => run!(bang, RunMode.bang) : null,
                ),
              if (command != null)
                tool(
                  const ValueKey('run-window'),
                  Icons.open_in_new,
                  bang != null ? 'Run in a window' : 'multi-line: run in a window',
                  () => run!(command, RunMode.window),
                ),
              if (prefs != null)
                tool(
                  const ValueKey('wrap-code'),
                  wrap ? Icons.wrap_text : Icons.swap_horiz,
                  wrap ? 'Lines wrap. Tap to scroll sideways instead' : 'Lines scroll sideways. Tap to wrap them',
                  () => prefs.setWrapCode(!wrap),
                ),
              tool(const ValueKey('copy-code'), Icons.copy, 'Copy', () {
                Clipboard.setData(ClipboardData(text: text));
                ScaffoldMessenger.maybeOf(context)?.showSnackBar(const SnackBar(content: Text('Copied')));
              }),
            ],
          ),
          if (wrap)
            Padding(key: const ValueKey('code-wrapped'), padding: const EdgeInsets.fromLTRB(10, 0, 10, 10), child: body)
          else
            SingleChildScrollView(
              key: const ValueKey('code-sideways'),
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.fromLTRB(10, 0, 10, 10),
              child: body,
            ),
        ],
      ),
    );
  }
}
