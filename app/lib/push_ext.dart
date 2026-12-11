/// The bridge to the iOS notification service extension.
///
/// A push that arrives while the app is closed is shown by iOS itself. The
/// extension (ios/NotificationService) opens it on the phone and writes the
/// real text, and for that it needs the push keys and the "Show session
/// names" choice. It cannot read the app's own storage, so the app keeps a
/// copy for it in a keychain group the two share (ios/Shared/PushShared.swift).
/// Nothing here runs on Android, where the app's own push handler does it.
library;

import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';

const _channel = MethodChannel('porthole/push_extension');

/// Hands the extension [keys] (raw 32-byte push keys) and [names]. A
/// variable so tests can see what would be written.
Future<void> Function(List<Uint8List> keys, bool names) writePushExtension = _write;

Future<void> _write(List<Uint8List> keys, bool names) async {
  if (!Platform.isIOS) return;
  try {
    await _channel.invokeMethod<void>('sync', {'keys': [for (final k in keys) base64.encode(k)], 'names': names});
  } catch (_) {
    // Without the copy the extension shows the relay's fixed text, as before.
  }
}

/// The raw keys in the app's stored list of `'<machine id>:<base64url key>'`.
List<Uint8List> pushKeyBytes(Iterable<String> entries) {
  final out = <Uint8List>[];
  for (final e in entries) {
    final i = e.indexOf(':');
    if (i < 0) continue;
    try {
      final k = base64Url.decode(e.substring(i + 1));
      if (k.length == 32) out.add(k);
    } catch (_) {}
  }
  return out;
}
