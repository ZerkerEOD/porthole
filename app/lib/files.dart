/// Files on a session's machine that the app can fetch by path: which paths
/// count, what kind each is, and where a downloaded copy is kept.
library;

import 'dart:typed_data';

/// What a file is, by its extension: how the chat shows it and what opens it.
enum FileKind {
  image('Image'),
  video('Video'),
  audio('Audio'),
  pdf('PDF'),
  text('Text'),
  web('Web page'),
  other('File');

  const FileKind(this.label);
  final String label;
}

/// The extensions a daemon serves by path, and the kind of each. The daemon
/// has the same list and is the one that decides; this one only keeps the
/// app from asking for files it would be refused.
const _kinds = <String, FileKind>{
  'png': FileKind.image,
  'jpg': FileKind.image,
  'jpeg': FileKind.image,
  'webp': FileKind.image,
  'gif': FileKind.image,
  'heic': FileKind.image,
  'mp4': FileKind.video,
  'mov': FileKind.video,
  'm4v': FileKind.video,
  'webm': FileKind.video,
  'mp3': FileKind.audio,
  'm4a': FileKind.audio,
  'wav': FileKind.audio,
  'ogg': FileKind.audio,
  'aac': FileKind.audio,
  'flac': FileKind.audio,
  'pdf': FileKind.pdf,
  'md': FileKind.text,
  'txt': FileKind.text,
  'log': FileKind.text,
  'csv': FileKind.text,
  'tsv': FileKind.text,
  'json': FileKind.text,
  'html': FileKind.web,
  'htm': FileKind.web,
};

/// The extension of a path or file name, lower case and without the dot;
/// empty when it has none.
String fileExtension(String path) {
  final name = fileName(path);
  final dot = name.lastIndexOf('.');
  return dot <= 0 || dot == name.length - 1 ? '' : name.substring(dot + 1).toLowerCase();
}

/// The last element of a path.
String fileName(String path) {
  final cut = path.replaceAll(RegExp(r'/+$'), '');
  return cut.substring(cut.lastIndexOf('/') + 1);
}

/// The kind of the file a path names; [FileKind.other] for an extension the
/// daemon does not serve.
FileKind fileKind(String path) => _kinds[fileExtension(path)] ?? FileKind.other;

/// The image types the chat draws inline.
bool isInlineImage(String path) => const {'png', 'jpg', 'jpeg', 'webp', 'gif'}.contains(fileExtension(path));

/// True for a path the daemon may serve: any path with a served extension
/// that is not a hidden file. Absolute, home-relative (`~/…`) or relative
/// to the session's folder.
bool isServedPath(String path) {
  if (path.isEmpty || path.contains('\n') || path.contains('://')) return false;
  final name = fileName(path);
  return !name.startsWith('.') && fileKind(path) != FileKind.other;
}

final _servedExt = _kinds.keys.where((e) => !const {'png', 'jpg', 'jpeg', 'webp', 'gif'}.contains(e)).join('|');

final _barePath = RegExp(
  r'(?<![\w/.~(\]:-])((?:~/|/)[^\s`'
  "'"
  r'"()<>\[\]]+\.(?:'
  '$_servedExt'
  r'))(?![\w/])',
  caseSensitive: false,
);

/// Absolute or home-relative paths to files other than inline images in a
/// message, in prose and in inline code, in order and without repeats.
/// Fenced code and markdown links are left out: a link opens when tapped.
List<String> bareFilePaths(String text, {int max = 6}) {
  final prose = text.replaceAll(RegExp(r'```[\s\S]*?(```|$)'), ' ').replaceAll(RegExp(r'!?\[[^\[\]]*\]\([^\s)]*\)'), ' ');
  final out = <String>[];
  for (final m in _barePath.allMatches(prose)) {
    final p = m.group(1)!;
    if (!isServedPath(p)) continue;
    if (!out.contains(p)) out.add(p);
    if (out.length >= max) break;
  }
  return out;
}

final _attachedFileLine = RegExp(r'^Attached (image|file): (\S.*)$');

/// The line a message carries for a file saved on the machine at [path].
String attachedLine(String path) => '${isInlineImage(path) ? 'Attached image' : 'Attached file'}: $path';

/// [text] followed by one line for each attached file.
String withAttachments(String text, List<String> paths) {
  final lines = paths.map(attachedLine).join('\n');
  if (lines.isEmpty) return text.trim();
  return text.trim().isEmpty ? lines : '${text.trim()}\n\n$lines';
}

/// A sent message as its text and what was attached to it: the paths of its
/// `Attached image: <path>` and `Attached file: <path>` lines, which the
/// composer writes for a file saved on the machine. Those lines are left out
/// of the text.
({String text, List<String> images, List<String> files}) splitAttachments(String message) {
  if (!message.contains('Attached ')) return (text: message, images: const [], files: const []);
  final keep = <String>[], images = <String>[], files = <String>[];
  for (final line in message.split('\n')) {
    final m = _attachedFileLine.firstMatch(line.trimRight());
    final path = m?.group(2);
    final absolute = path != null && (path.startsWith('/') || path.startsWith('~/'));
    if (m != null && absolute && m.group(1) == 'image' && isInlineImage(path)) {
      images.add(path);
    } else if (m != null && absolute && m.group(1) == 'file') {
      files.add(path);
    } else {
      keep.add(line);
    }
  }
  return (text: keep.join('\n').trim(), images: images, files: files);
}

/// What the machine says about a file before it is fetched.
class RemoteFile {
  const RemoteFile({required this.size, required this.mediaType, this.modified = ''});
  final int size;
  final String mediaType;

  /// The Last-Modified header as sent; with the size it tells one version
  /// of a file from the next.
  final String modified;
}

/// A file transfer that did not happen, with a message fit to show.
class FileError implements Exception {
  const FileError(this.message, {this.cancelled = false});
  final String message;

  /// True when the person stopped it.
  final bool cancelled;
  @override
  String toString() => message;
}

/// A file picked on the phone, waiting to be sent to the machine.
class LocalFile {
  const LocalFile({required this.name, required this.size, required this.open, this.thumb});
  final String name;
  final int size;

  /// Opens the content for reading; called once per upload attempt.
  final Stream<List<int>> Function() open;

  /// The bytes of a small image, for a preview; null for anything else.
  final List<int>? thumb;

  bool get isImage => isInlineImage(name);
}

/// The image type from a file's first bytes: image/png, image/jpeg,
/// image/gif or image/webp, or null for anything else.
String? sniffImageType(Uint8List b) {
  bool at(int i, List<int> sig) => b.length >= i + sig.length && [for (var k = 0; k < sig.length; k++) b[i + k] == sig[k]].every((x) => x);
  if (at(0, [0x89, 0x50, 0x4E, 0x47])) return 'image/png';
  if (at(0, [0xFF, 0xD8, 0xFF])) return 'image/jpeg';
  if (at(0, [0x47, 0x49, 0x46, 0x38])) return 'image/gif';
  if (at(0, [0x52, 0x49, 0x46, 0x46]) && at(8, [0x57, 0x45, 0x42, 0x50])) return 'image/webp';
  return null;
}
