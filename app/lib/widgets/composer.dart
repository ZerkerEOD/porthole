import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:image_picker/image_picker.dart';

import '../files.dart';
import '../models.dart';

export '../files.dart' show LocalFile, sniffImageType;

/// Most files one message can carry.
const maxAttachments = 10;

/// Largest image kept in memory to draw its preview.
const _maxThumbBytes = 12 * 1024 * 1024;

/// Sends one picked file to the machine and returns its path there,
/// reporting how far it has got.
typedef UploadFile = Future<String> Function(LocalFile file, void Function(int sent, int total) onProgress);

/// The message text sent for an attached image saved at [path].
String withAttachedImage(String text, String path) => withAttachments(text, [path]);

/// A picked image or video as a [LocalFile]; a small image keeps its bytes
/// for the preview.
Future<LocalFile> localFileFromPicker(XFile f) async {
  final size = await f.length();
  List<int>? thumb;
  if (isInlineImage(f.name) && size <= _maxThumbBytes) thumb = await f.readAsBytes();
  return LocalFile(name: f.name.isEmpty ? 'file' : f.name, size: size, open: () => f.openRead(), thumb: thumb);
}

/// Asks where to attach from (camera, photos and videos, files) and returns
/// what was picked; empty when the person backed out. With [anyFile] false
/// only one image is offered, which is what an older daemon takes.
Future<List<LocalFile>> pickAttachments(BuildContext context, {required bool anyFile}) async {
  final source = await showModalBottomSheet<String>(
    context: context,
    showDragHandle: true,
    builder: (context) => SafeArea(
      child: Column(mainAxisSize: MainAxisSize.min, children: [
        ListTile(leading: const Icon(Icons.photo_camera_outlined), title: const Text('Camera'), onTap: () => Navigator.of(context).pop('camera')),
        if (anyFile) ...[
          ListTile(leading: const Icon(Icons.photo_library_outlined), title: const Text('Photos and videos'), onTap: () => Navigator.of(context).pop('media')),
          ListTile(leading: const Icon(Icons.attach_file), title: const Text('Files'), subtitle: const Text('PDF, text, audio or anything else'), onTap: () => Navigator.of(context).pop('files')),
        ] else
          ListTile(leading: const Icon(Icons.photo_library_outlined), title: const Text('Photo library'), onTap: () => Navigator.of(context).pop('gallery')),
      ]),
    ),
  );
  final picked = <LocalFile>[];
  switch (source) {
    case 'camera' || 'gallery':
      // The picker scales photos to 2048 px on the long side and re-encodes
      // JPEG at quality 85; a PNG stays a PNG.
      final f = await ImagePicker().pickImage(source: source == 'camera' ? ImageSource.camera : ImageSource.gallery, maxWidth: 2048, maxHeight: 2048, imageQuality: 85, requestFullMetadata: false);
      if (f == null) break;
      final bytes = await f.readAsBytes();
      final type = sniffImageType(bytes);
      if (type == null) throw const FileError('Only PNG, JPEG, WebP and GIF images can be attached from here.');
      final ext = switch (type) {
        'image/jpeg' => 'jpg',
        'image/webp' => 'webp',
        'image/gif' => 'gif',
        _ => 'png',
      };
      final stem = f.name.replaceAll(RegExp(r'\.[A-Za-z0-9]+$'), '');
      picked.add(LocalFile(name: '${stem.isEmpty ? 'image' : stem}.$ext', size: bytes.length, open: () => Stream.value(bytes), thumb: bytes));
    case 'media':
      for (final f in await ImagePicker().pickMultipleMedia(maxWidth: 2048, maxHeight: 2048, imageQuality: 85, requestFullMetadata: false)) {
        picked.add(await localFileFromPicker(f));
      }
    case 'files':
      for (final f in await FilePicker.pickFiles()) {
        picked.add(LocalFile(name: f.name.isEmpty ? 'file' : f.name, size: await f.length() ?? 0, open: f.readAsByteStream));
      }
  }
  return picked;
}

/// Multi-line input with slash-command autocomplete. The text is editable
/// while the machine is unreachable; only Send waits for the connection.
class Composer extends StatefulWidget {
  const Composer({super.key, required this.onSend, required this.skills, this.enabled = true, this.online = true, this.hint = 'Message', this.capitalize = true, this.readOnlyHint = 'Read-only: not running in tmux', this.initialText = '', this.onChanged, this.onUpload, this.anyFile = false});
  final Future<void> Function(String text) onSend;

  /// Uploads an attached file to the machine and returns its path there;
  /// null hides the attach button.
  final UploadFile? onUpload;

  /// Whether the machine takes files of any kind, and several at once.
  /// Without it one image can be attached, as older daemons allow.
  final bool anyFile;
  final List<Skill> skills;
  final bool enabled;
  /// False while the connection is down: Send is disabled and the field
  /// says so.
  final bool online;
  final String hint;

  /// Whether the keyboard starts each sentence with a capital, as a message
  /// field does. Off for the row under the terminal view: what is typed
  /// there goes into a terminal as it is, a "y" or a password included.
  final bool capitalize;

  /// Shown in place of [hint] when nothing can be typed into the session.
  final String readOnlyHint;
  /// The draft restored into the field when the composer is built.
  final String initialText;
  /// Every edit, and an empty string once a send went through.
  final void Function(String text)? onChanged;
  @override
  State<Composer> createState() => ComposerState();
}

class ComposerState extends State<Composer> {
  late final _ctl = TextEditingController(text: widget.initialText);
  final _focus = FocusNode();
  bool _sending = false;
  final List<LocalFile> _files = [];

  /// How far the upload of each attached file has got, 0 to 1.
  final Map<LocalFile, double> _progress = {};

  /// The files attached and not sent yet.
  List<LocalFile> get pendingFiles => List.unmodifiable(_files);

  /// Attaches [file] as if it had been picked; for tests, which cannot
  /// drive the platform pickers.
  @visibleForTesting
  void attachForTest(LocalFile file) => setState(() => _files.add(file));

  int get _room => (widget.anyFile ? maxAttachments : 1) - _files.length;

  Future<void> _pick() async {
    final messenger = ScaffoldMessenger.of(context);
    if (_room <= 0) {
      messenger.showSnackBar(SnackBar(content: Text(widget.anyFile ? 'A message carries at most $maxAttachments files.' : 'Remove the attached image first.')));
      return;
    }
    try {
      final picked = await pickAttachments(context, anyFile: widget.anyFile);
      if (!mounted || picked.isEmpty) return;
      final empty = picked.where((f) => f.size <= 0).toList();
      picked.removeWhere((f) => f.size <= 0);
      final over = picked.length - _room;
      setState(() => _files.addAll(picked.take(_room)));
      if (!widget.anyFile && _files.any((f) => f.size > maxImageBytes)) {
        setState(() => _files.removeWhere((f) => f.size > maxImageBytes));
        messenger.showSnackBar(const SnackBar(content: Text('The image is too large to send (the limit is 10 MB).')));
      } else if (over > 0) {
        messenger.showSnackBar(SnackBar(content: Text('A message carries at most $maxAttachments files; $over left out.')));
      } else if (empty.isNotEmpty) {
        messenger.showSnackBar(SnackBar(content: Text('${empty.first.name} is empty and was left out.')));
      }
    } catch (e) {
      messenger.showSnackBar(SnackBar(content: Text(e is FileError ? e.message : 'Could not attach: $e')));
    }
  }

  @override
  void dispose() {
    _ctl.dispose();
    _focus.dispose();
    super.dispose();
  }

  List<Skill> get _matches {
    final t = _ctl.text;
    if (!t.startsWith('/') || t.contains('\n')) return const [];
    final q = t.substring(1).toLowerCase();
    final head = q.split(' ').first;
    if (q.contains(' ')) return const [];
    return widget.skills.where((s) => s.name.toLowerCase().contains(head)).take(8).toList();
  }

  Future<void> _send() async {
    var text = _ctl.text.trim();
    final files = List.of(_files);
    if ((text.isEmpty && files.isEmpty) || _sending) return;
    setState(() => _sending = true);
    try {
      final upload = widget.onUpload;
      if (files.isNotEmpty && upload != null) {
        // One after another: a phone's uplink is the limit, and a failure
        // names one file.
        final paths = <String>[];
        for (final f in files) {
          paths.add(await upload(f, (sent, total) {
            if (mounted && total > 0) setState(() => _progress[f] = sent / total);
          }));
        }
        text = withAttachments(text, paths);
      }
      await widget.onSend(text);
      _ctl.clear();
      if (mounted) setState(() => _files.removeWhere(files.contains));
      widget.onChanged?.call('');
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('$e')));
    } finally {
      if (mounted) {
        setState(() {
          _sending = false;
          _progress.clear();
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final matches = _matches;
    return Material(
      color: cs.surfaceContainer,
      child: SafeArea(
        top: false,
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          if (matches.isNotEmpty)
            ConstrainedBox(
              constraints: const BoxConstraints(maxHeight: 220),
              child: ListView(
                shrinkWrap: true,
                children: [
                  for (final s in matches)
                    ListTile(
                      dense: true,
                      leading: Icon(s.source == 'builtin' ? Icons.bolt : Icons.auto_awesome, size: 18),
                      title: Text('/${s.name}', style: const TextStyle(fontFamily: 'monospace')),
                      subtitle: s.description.isNotEmpty ? Text(s.description, maxLines: 2, overflow: TextOverflow.ellipsis) : null,
                      trailing: Text(s.source, style: Theme.of(context).textTheme.labelSmall),
                      onTap: () {
                        _ctl.text = '/${s.name} ';
                        _ctl.selection = TextSelection.collapsed(offset: _ctl.text.length);
                        widget.onChanged?.call(_ctl.text);
                        setState(() {});
                        _focus.requestFocus();
                      },
                    ),
                ],
              ),
            ),
          if (_files.isNotEmpty)
            Align(
              alignment: Alignment.centerLeft,
              child: SingleChildScrollView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.fromLTRB(12, 8, 12, 0),
                child: Row(key: const ValueKey('pending-files'), children: [for (final f in _files) Padding(padding: const EdgeInsets.only(right: 6), child: _fileChip(context, f))]),
              ),
            ),
          Padding(
            padding: const EdgeInsets.fromLTRB(8, 6, 4, 6),
            child: Row(crossAxisAlignment: CrossAxisAlignment.end, children: [
              if (widget.onUpload != null)
                IconButton(
                  key: const ValueKey('attach-image'),
                  tooltip: widget.anyFile ? 'Attach files' : 'Attach an image',
                  onPressed: widget.enabled && !_sending ? _pick : null,
                  icon: Icon(widget.anyFile ? Icons.attach_file : Icons.add_photo_alternate_outlined),
                ),
              Expanded(
                child: TextField(
                  controller: _ctl,
                  focusNode: _focus,
                  enabled: widget.enabled,
                  minLines: 1,
                  maxLines: 6,
                  textCapitalization: widget.capitalize ? TextCapitalization.sentences : TextCapitalization.none,
                  textInputAction: TextInputAction.newline,
                  onChanged: (t) {
                    widget.onChanged?.call(t);
                    setState(() {});
                  },
                  decoration: InputDecoration(
                    hintText: widget.enabled ? widget.hint : widget.readOnlyHint,
                    helperText: widget.enabled && !widget.online ? 'Sends when reconnected' : null,
                    border: OutlineInputBorder(borderRadius: BorderRadius.circular(20), borderSide: BorderSide.none),
                    filled: true,
                    isDense: true,
                    contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
                  ),
                ),
              ),
              IconButton.filled(onPressed: widget.enabled && widget.online && !_sending ? _send : null, icon: _sending ? const SizedBox(width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2)) : const Icon(Icons.send)),
            ]),
          ),
        ]),
      ),
    );
  }

  /// One attached file above the field: a preview or an icon, its name and
  /// size, upload progress while sending, and a remove button.
  Widget _fileChip(BuildContext context, LocalFile f) {
    final cs = Theme.of(context).colorScheme;
    final thumb = f.thumb;
    final progress = _progress[f];
    return Container(
      key: const ValueKey('pending-image'),
      padding: const EdgeInsets.fromLTRB(4, 4, 0, 4),
      decoration: BoxDecoration(color: cs.surfaceContainerHighest, borderRadius: BorderRadius.circular(10)),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        ClipRRect(
          borderRadius: BorderRadius.circular(6),
          child: thumb != null
              ? Image.memory(thumb is Uint8List ? thumb : Uint8List.fromList(thumb), height: 48, width: 48, fit: BoxFit.cover, errorBuilder: (_, _, _) => const SizedBox(width: 48, height: 48, child: Icon(Icons.image_outlined)))
              : SizedBox(width: 48, height: 48, child: Icon(_kindIcon(fileKind(f.name)), color: cs.primary)),
        ),
        const SizedBox(width: 8),
        ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 180),
          child: Text(
            progress != null && _sending ? '${f.name} · ${(progress * 100).round()}%' : '${f.name} · ${compactBytes(f.size)}',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(fontSize: 12),
          ),
        ),
        IconButton(
          key: const ValueKey('remove-image'),
          tooltip: 'Remove',
          visualDensity: VisualDensity.compact,
          iconSize: 18,
          onPressed: _sending ? null : () => setState(() => _files.remove(f)),
          icon: const Icon(Icons.close),
        ),
      ]),
    );
  }
}

IconData _kindIcon(FileKind k) => switch (k) {
      FileKind.image => Icons.image_outlined,
      FileKind.video => Icons.movie_outlined,
      FileKind.audio => Icons.audiotrack_outlined,
      FileKind.pdf => Icons.picture_as_pdf_outlined,
      FileKind.text => Icons.description_outlined,
      FileKind.web => Icons.language,
      FileKind.other => Icons.insert_drive_file_outlined,
    };

/// Largest image a daemon from before the HTTP routes accepts.
const maxImageBytes = 10 * 1024 * 1024;
