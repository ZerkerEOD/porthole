/// Files in the chat that are not inline images: a tile with the name and
/// size, a download with progress, and Open, which hands the copy to
/// whatever on the phone shows that kind of file.
library;

import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:open_filex/open_filex.dart';
import 'package:url_launcher/url_launcher.dart';

import '../client.dart';
import '../files.dart';
import '../models.dart';
import 'event_tile.dart';

/// Hands a downloaded file to the system: Quick Look on iOS, the app the
/// person picks on Android. Returns null when it opened, otherwise why not.
/// Tests replace it.
Future<String?> Function(File file) openWithSystem = _openWithSystem;

Future<String?> _openWithSystem(File file) async {
  final r = await OpenFilex.open(file.path);
  return switch (r.type) {
    ResultType.done => null,
    ResultType.noAppToOpen => 'No app on this phone opens ${fileExtension(file.path).toUpperCase()} files',
    ResultType.fileNotFound => 'The downloaded copy is gone; download it again',
    ResultType.permissionDenied => 'The phone refused to open the file',
    ResultType.error => r.message,
  };
}

/// Opens a web address in the browser. Tests replace it.
Future<bool> Function(Uri url) openWebLink = (url) => launchUrl(url, mode: LaunchMode.externalApplication);

/// Largest text file shown inside the app; a larger one goes to the system.
const maxTextViewBytes = 2 * 1024 * 1024;

IconData fileIcon(FileKind k) => switch (k) {
      FileKind.image => Icons.image_outlined,
      FileKind.video => Icons.movie_outlined,
      FileKind.audio => Icons.audiotrack_outlined,
      FileKind.pdf => Icons.picture_as_pdf_outlined,
      FileKind.text => Icons.description_outlined,
      FileKind.web => Icons.language,
      FileKind.other => Icons.insert_drive_file_outlined,
    };

/// Shows a downloaded file: text inside the app, anything else with the
/// system.
Future<void> openDownloaded(BuildContext context, File file, {required String path}) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  if (fileKind(path) == FileKind.text) {
    var small = false;
    try {
      small = file.lengthSync() <= maxTextViewBytes;
    } catch (_) {}
    if (small && context.mounted) {
      await Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => TextFileViewer(file: file, path: path)));
      return;
    }
  }
  final err = await openWithSystem(file);
  if (err != null) messenger?.showSnackBar(SnackBar(content: Text(err)));
}

/// What a link in a reply does when tapped: a web address opens in the
/// browser, a path to a file the machine serves opens that file.
Future<void> openLink(BuildContext context, String url, {DaemonClient? client, String? sessionKey}) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  final uri = Uri.tryParse(url.trim());
  if (uri != null && const {'http', 'https', 'mailto'}.contains(uri.scheme)) {
    var ok = false;
    try {
      ok = await openWebLink(uri);
    } catch (_) {}
    if (!ok) messenger?.showSnackBar(SnackBar(content: Text('Could not open $url')));
    return;
  }
  var path = url.trim();
  if (path.startsWith('file://')) path = Uri.decodeFull(path.substring('file://'.length));
  // "path:12" and "path#L12" point at a line; the file is what opens.
  path = path.replaceFirst(RegExp(r'(:\d+(:\d+)?|#L?\d+.*)$'), '');
  if (client == null || sessionKey == null || !client.filesHttp || !isServedPath(path)) {
    messenger?.showSnackBar(SnackBar(content: Text(path.isEmpty ? 'Nothing to open' : 'Cannot open $path from here')));
    return;
  }
  await showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    builder: (context) => SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
        child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
          SelectableText(path, style: const TextStyle(fontFamily: 'monospace', fontSize: 12)),
          const SizedBox(height: 10),
          FileTile(client: client, sessionKey: sessionKey, path: path, showUnavailable: true),
        ]),
      ),
    ),
  );
}

/// The files a message names, one tile each.
class FileTiles extends StatelessWidget {
  const FileTiles({super.key, required this.client, required this.sessionKey, required this.paths, this.showUnavailable = false});
  final DaemonClient client;
  final String sessionKey;
  final List<String> paths;

  /// Whether a file the machine will not serve still gets a tile saying so.
  /// A path only mentioned in a reply does not; an attachment does.
  final bool showUnavailable;

  @override
  Widget build(BuildContext context) => Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [for (final p in paths) FileTile(key: ValueKey('file-$p'), client: client, sessionKey: sessionKey, path: p, showUnavailable: showUnavailable)],
      );
}

/// One file on the session's machine: its name, size and kind, and a
/// button that downloads it and then opens it.
class FileTile extends StatefulWidget {
  const FileTile({super.key, required this.client, required this.sessionKey, required this.path, this.showUnavailable = false});
  final DaemonClient client;
  final String sessionKey;
  final String path;
  final bool showUnavailable;

  @override
  State<FileTile> createState() => _FileTileState();
}

class _FileTileState extends State<FileTile> {
  late Future<RemoteFile> _info;
  File? _copy;
  double? _progress;
  bool _loading = false, _stop = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _stat();
  }

  @override
  void didUpdateWidget(FileTile old) {
    super.didUpdateWidget(old);
    if (old.path != widget.path || old.sessionKey != widget.sessionKey || old.client != widget.client) {
      _copy = null;
      _error = null;
      _stat();
    }
  }

  void _stat() {
    final f = _info = widget.client.statFile(widget.sessionKey, widget.path);
    f.then<void>((st) async {
      final copy = await widget.client.downloaded(widget.path, st);
      if (mounted && identical(f, _info) && copy != null) setState(() => _copy = copy);
    }, onError: (Object _) {});
  }

  Future<void> _download() async {
    if (_loading) return;
    setState(() {
      _loading = true;
      _stop = false;
      _error = null;
      _progress = null;
    });
    try {
      final f = await widget.client.fetchFile(
        widget.sessionKey,
        widget.path,
        cancelled: () => _stop || !mounted,
        onProgress: (got, total) {
          if (mounted && total > 0) setState(() => _progress = got / total);
        },
      );
      if (!mounted) return;
      setState(() => _copy = f);
      await _open();
    } catch (e) {
      if (mounted && !(e is FileError && e.cancelled)) setState(() => _error = '$e');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _open() async {
    final f = _copy;
    if (f == null) return;
    if (!f.existsSync()) {
      // The system emptied the temporary folder.
      if (mounted) setState(() => _copy = null);
      return _download();
    }
    if (mounted) await openDownloaded(context, f, path: widget.path);
  }

  @override
  Widget build(BuildContext context) => FutureBuilder<RemoteFile>(
        future: _info,
        builder: (context, snap) {
          final cs = Theme.of(context).colorScheme;
          final kind = fileKind(widget.path);
          final name = fileName(widget.path);
          if (snap.hasError) {
            if (!widget.showUnavailable) return const SizedBox.shrink();
            return _frame(cs, kind, name, '${snap.error}', null, faded: true);
          }
          final st = snap.data;
          if (st == null) return _frame(cs, kind, name, kind.label, const SizedBox(width: 40, height: 40));
          final detail = _error ?? (_loading && _progress != null ? '${compactBytes((st.size * _progress!).round())} of ${compactBytes(st.size)}' : '${compactBytes(st.size)} · ${kind.label}');
          final Widget action;
          if (_loading) {
            action = IconButton(
              key: const ValueKey('file-stop'),
              tooltip: 'Stop',
              onPressed: () => setState(() => _stop = true),
              icon: Stack(alignment: Alignment.center, children: [
                SizedBox(width: 26, height: 26, child: CircularProgressIndicator(strokeWidth: 2.5, value: _progress)),
                const Icon(Icons.close, size: 14),
              ]),
            );
          } else if (_copy != null) {
            action = TextButton(key: const ValueKey('file-open'), onPressed: _open, child: const Text('Open'));
          } else {
            action = IconButton(key: const ValueKey('file-download'), tooltip: _error == null ? 'Download' : 'Try again', onPressed: _download, icon: Icon(_error == null ? Icons.download_outlined : Icons.refresh));
          }
          return _frame(cs, kind, name, detail, action, onTap: _loading ? null : (_copy != null ? _open : _download), error: _error != null);
        },
      );

  Widget _frame(ColorScheme cs, FileKind kind, String name, String detail, Widget? action, {VoidCallback? onTap, bool faded = false, bool error = false}) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 3),
        child: Material(
          color: cs.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(10),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: onTap,
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 340, minHeight: 52),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 6, 4, 6),
                child: Row(mainAxisSize: MainAxisSize.min, children: [
                  Icon(fileIcon(kind), size: 22, color: faded ? cs.outline : cs.primary),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
                      Text(name, maxLines: 1, overflow: TextOverflow.ellipsis, style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600, color: faded ? cs.outline : cs.onSurface)),
                      Text(detail, maxLines: 2, overflow: TextOverflow.ellipsis, style: TextStyle(fontSize: 11, color: error ? cs.error : cs.onSurfaceVariant)),
                    ]),
                  ),
                  const SizedBox(width: 4),
                  ?action,
                ]),
              ),
            ),
          ),
        ),
      );
}

/// A text file read from its downloaded copy: Markdown rendered, anything
/// else in a fixed-width face.
class TextFileViewer extends StatelessWidget {
  const TextFileViewer({super.key, required this.file, required this.path});
  final File file;
  final String path;

  // At most [maxTextViewBytes], so one read is quick enough.
  Future<String> _read() => Future.sync(() => utf8.decode(file.readAsBytesSync(), allowMalformed: true));

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: Text(fileName(path), style: const TextStyle(fontSize: 15)),
          actions: [
            IconButton(
              tooltip: 'Open in another app',
              icon: const Icon(Icons.open_in_new),
              onPressed: () async {
                final messenger = ScaffoldMessenger.of(context);
                final err = await openWithSystem(file);
                if (err != null) messenger.showSnackBar(SnackBar(content: Text(err)));
              },
            ),
          ],
        ),
        body: FutureBuilder<String>(
          future: _read(),
          builder: (context, snap) {
            if (snap.hasError) return Center(child: Text('Could not read the file: ${snap.error}'));
            final text = snap.data;
            if (text == null) return const Center(child: CircularProgressIndicator());
            final md = fileExtension(path) == 'md';
            return SingleChildScrollView(
              padding: const EdgeInsets.all(14),
              child: md
                  ? GptMarkdown(
                      text,
                      style: Theme.of(context).textTheme.bodyMedium,
                      onLinkTap: (url, _) => openLink(context, url),
                      codeBuilder: (context, name, code, closed) => CodeBlockView(lang: name, code: code),
                    )
                  : SelectableText(text, style: const TextStyle(fontFamily: 'monospace', fontSize: 12, height: 1.35)),
            );
          },
        ),
      );
}
