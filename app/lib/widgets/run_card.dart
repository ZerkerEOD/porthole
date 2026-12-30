import 'dart:async';

import 'package:flutter/material.dart';

import '../main.dart';
import '../models.dart';

/// One command running in a tmux window next to the session: its state,
/// how long it has run, the last lines of output and what happens to them.
class RunCard extends StatefulWidget {
  const RunCard({super.key, required this.run, this.onStop, this.onOpen, this.onDismiss, this.onFullOutput, this.onSecret});
  final Run run;
  final VoidCallback? onStop;

  /// Opens the password entry; offered while the command waits for one.
  final VoidCallback? onSecret;

  /// Shows the run's window; offered only while it runs.
  final VoidCallback? onOpen;
  final VoidCallback? onDismiss;

  /// Shows the saved output of a finished run.
  final VoidCallback? onFullOutput;

  @override
  State<RunCard> createState() => _RunCardState();
}

class _RunCardState extends State<RunCard> {
  Timer? _tick;

  @override
  void initState() {
    super.initState();
    _sync();
  }

  @override
  void didUpdateWidget(RunCard old) {
    super.didUpdateWidget(old);
    _sync();
  }

  /// A one-second tick for the elapsed time while the command runs.
  void _sync() {
    if (widget.run.isDone) {
      _tick?.cancel();
      _tick = null;
    } else {
      _tick ??= Timer.periodic(const Duration(seconds: 1), (_) {
        if (mounted) setState(() {});
      });
    }
  }

  @override
  void dispose() {
    _tick?.cancel();
    super.dispose();
  }

  static String _elapsed(Duration d) {
    final s = d.inSeconds;
    if (s < 60) return '${s}s';
    if (s < 3600) return '${s ~/ 60}m ${(s % 60).toString().padLeft(2, '0')}s';
    return '${s ~/ 3600}h ${((s % 3600) ~/ 60).toString().padLeft(2, '0')}m';
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final r = widget.run;
    final Widget glyph = !r.isDone
        ? const SizedBox(
            width: 14,
            height: 14,
            child: CircularProgressIndicator(key: ValueKey('state-ring'), strokeWidth: 2, color: workingBlue),
          )
        : Icon(r.failed ? Icons.error : Icons.check_circle, key: const ValueKey('run-state'), size: 16, color: r.failed ? crimsonBright : readyGreen);
    final status = !r.isDone ? 'running' : (r.stopped ? 'stopped' : (r.exit == null ? 'done' : 'exit ${r.exit}'));
    final footer = [
      if (r.fed) 'Output sent to the session' else if (r.queued) 'Output queued for the next turn',
      if (r.recovered) 'recovered after the daemon restarted',
    ].join(' · ');
    final lines = r.tailLines;
    return Card(
      key: ValueKey('run-${r.id}'),
      margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
      color: cs.surfaceContainerHigh,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 10, 8, 4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                glyph,
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    '\$ ${r.command.replaceAll('\n', ' ')}',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontFamily: 'monospace', fontSize: 13, fontWeight: FontWeight.w600),
                  ),
                ),
                const SizedBox(width: 8),
                Text('$status · ${_elapsed(r.elapsed())}', style: TextStyle(fontSize: 11, color: r.failed ? crimsonBright : cs.onSurfaceVariant)),
              ],
            ),
            if (lines.isNotEmpty)
              Container(
                width: double.infinity,
                margin: const EdgeInsets.only(top: 8, right: 4),
                constraints: const BoxConstraints(maxHeight: 10 * 12 * 1.3 + 16),
                decoration: BoxDecoration(color: cs.surfaceContainerLowest, borderRadius: BorderRadius.circular(6)),
                child: SingleChildScrollView(
                  reverse: true,
                  padding: const EdgeInsets.all(8),
                  child: SelectableText(lines.join('\n'), style: const TextStyle(fontFamily: 'monospace', fontSize: 12, height: 1.3)),
                ),
              ),
            if (r.wantsSecret)
              Padding(
                padding: const EdgeInsets.only(top: 8, right: 4),
                child: Row(
                  key: const ValueKey('run-wants-secret'),
                  children: [
                    const Icon(Icons.key, size: 16, color: attentionAmber),
                    const SizedBox(width: 8),
                    const Expanded(child: Text('Waiting for a password', style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600, color: attentionAmber))),
                    if (widget.onSecret != null) FilledButton.tonal(onPressed: widget.onSecret, child: const Text('Enter password')),
                  ],
                ),
              ),
            Row(
              children: [
                Expanded(
                  child: footer.isEmpty
                      ? const SizedBox.shrink()
                      : Text(
                          footer,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: r.queued && !r.fed ? attentionAmber : cs.onSurfaceVariant),
                        ),
                ),
                if (!r.isDone && widget.onStop != null) TextButton(onPressed: widget.onStop, child: const Text('Stop')),
                if (!r.isDone && widget.onOpen != null && r.paneId.isNotEmpty) TextButton(onPressed: widget.onOpen, child: const Text('Open window')),
                if (r.isDone && widget.onFullOutput != null) TextButton(onPressed: widget.onFullOutput, child: const Text('Full output')),
                if (r.isDone && widget.onDismiss != null) TextButton(onPressed: widget.onDismiss, child: const Text('Dismiss')),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// A bottom sheet with a finished run's saved output in monospace.
Future<void> showRunLogSheet(BuildContext context, Run run, String text, {bool truncated = false}) => showModalBottomSheet<void>(
  context: context,
  showDragHandle: true,
  isScrollControlled: true,
  builder: (context) {
    final cs = Theme.of(context).colorScheme;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: MediaQuery.of(context).size.height * 0.85),
        child: Column(
          key: const ValueKey('run-log'),
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: Text(
                '\$ ${run.command.replaceAll('\n', ' ')}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontFamily: 'monospace', fontSize: 13, fontWeight: FontWeight.w600),
              ),
            ),
            if (truncated)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: Text('Truncated: the output was cut to 64 KB.', style: TextStyle(fontSize: 12, color: attentionAmber)),
              ),
            Flexible(
              child: Container(
                margin: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                decoration: BoxDecoration(color: cs.surfaceContainerLowest, borderRadius: BorderRadius.circular(6)),
                child: SingleChildScrollView(
                  padding: const EdgeInsets.all(10),
                  child: SingleChildScrollView(
                    scrollDirection: Axis.horizontal,
                    child: SelectableText(text.isEmpty ? '(no output)' : text, style: const TextStyle(fontFamily: 'monospace', fontSize: 12, height: 1.3)),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  },
);

/// Asks for the password a command is waiting for and hands it to [send],
/// which gives it to the machine. Nothing typed here is shown, suggested,
/// kept as a draft or left in the field: it goes out once, and the field is
/// emptied whether or not the machine took it. [send] returns null when it
/// did and the reason when it did not.
Future<void> showRunSecretSheet(BuildContext context, {required String command, required Future<String?> Function(String secret) send}) => showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => _RunSecretSheet(command: command, send: send),
    );

class _RunSecretSheet extends StatefulWidget {
  const _RunSecretSheet({required this.command, required this.send});
  final String command;
  final Future<String?> Function(String secret) send;

  @override
  State<_RunSecretSheet> createState() => _RunSecretSheetState();
}

class _RunSecretSheetState extends State<_RunSecretSheet> {
  final _ctl = TextEditingController();
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _ctl.clear();
    _ctl.dispose();
    super.dispose();
  }

  Future<void> _send() async {
    final secret = _ctl.text;
    if (secret.isEmpty || _busy) return;
    // Out of the field before anything else can go wrong.
    _ctl.clear();
    setState(() {
      _busy = true;
      _error = null;
    });
    final refused = await widget.send(secret);
    if (!mounted) return;
    if (refused == null) {
      Navigator.of(context).pop();
      return;
    }
    setState(() {
      _busy = false;
      _error = refused;
    });
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return SafeArea(
      child: Padding(
        padding: EdgeInsets.fromLTRB(16, 0, 16, 16 + MediaQuery.of(context).viewInsets.bottom),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('Enter password', style: Theme.of(context).textTheme.titleLarge),
            const SizedBox(height: 8),
            Text('\$ ${widget.command.replaceAll('\n', ' ')}', maxLines: 2, overflow: TextOverflow.ellipsis, style: const TextStyle(fontFamily: 'monospace', fontSize: 12)),
            const SizedBox(height: 12),
            TextField(
              key: const ValueKey('run-secret-field'),
              controller: _ctl,
              autofocus: true,
              obscureText: true,
              autocorrect: false,
              enableSuggestions: false,
              enableIMEPersonalizedLearning: false,
              keyboardType: TextInputType.visiblePassword,
              textInputAction: TextInputAction.send,
              onSubmitted: (_) => _send(),
              decoration: const InputDecoration(labelText: 'Password', border: OutlineInputBorder()),
            ),
            const SizedBox(height: 8),
            Text(
              'Typed into the command\'s window on the machine, and only while it is reading a hidden line. It is not shown, not kept on this phone and not written to any log.',
              style: Theme.of(context).textTheme.bodySmall,
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(_error!, key: const ValueKey('run-secret-error'), style: TextStyle(color: cs.error)),
              ),
            const SizedBox(height: 12),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(onPressed: _busy ? null : () => Navigator.of(context).pop(), child: const Text('Cancel')),
                const SizedBox(width: 8),
                FilledButton(onPressed: _busy ? null : _send, child: Text(_busy ? 'Sending…' : 'Send')),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// The input row under a command's window: a line of text for it, sent
/// with Enter, and the way to the password entry. What is typed here is
/// shown in the window like anything typed at its keyboard, and is not kept
/// as a draft.
class RunInputBar extends StatefulWidget {
  const RunInputBar({super.key, required this.onSend, required this.onSecret, this.enabled = true});

  /// Types the line and presses Enter; an empty line is Enter alone.
  final Future<void> Function(String text) onSend;
  final VoidCallback onSecret;
  final bool enabled;

  @override
  State<RunInputBar> createState() => _RunInputBarState();
}

class _RunInputBarState extends State<RunInputBar> {
  final _ctl = TextEditingController();
  bool _busy = false;

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  Future<void> _send() async {
    if (_busy) return;
    final text = _ctl.text;
    _ctl.clear();
    setState(() => _busy = true);
    try {
      await widget.onSend(text);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      top: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(8, 6, 8, 8),
        child: Row(children: [
          IconButton(
            key: const ValueKey('run-secret-button'),
            tooltip: 'Enter a password',
            onPressed: widget.enabled ? widget.onSecret : null,
            icon: const Icon(Icons.key),
          ),
          Expanded(
            child: TextField(
              key: const ValueKey('run-input-field'),
              controller: _ctl,
              enabled: widget.enabled,
              autocorrect: false,
              enableSuggestions: false,
              minLines: 1,
              maxLines: 3,
              textInputAction: TextInputAction.send,
              onSubmitted: (_) => _send(),
              decoration: InputDecoration(
                hintText: 'Type into this window',
                border: OutlineInputBorder(borderRadius: BorderRadius.circular(20), borderSide: BorderSide.none),
                filled: true,
                isDense: true,
                contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
              ),
            ),
          ),
          IconButton.filled(key: const ValueKey('run-input-send'), onPressed: widget.enabled && !_busy ? _send : null, icon: const Icon(Icons.send)),
        ]),
      ),
    );
  }
}
