import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// Where a chat opens.
enum OpenAt {
  lastRead('last_read', 'Last read position', 'Where you left off, with new messages below.'),
  lastMessage('last_message', 'Top of the last message', "The start of the agent's latest reply."),
  bottom('bottom', 'Bottom', 'The newest message.');

  const OpenAt(this.value, this.label, this.description);
  final String value, label, description;

  static OpenAt byValue(String? v) => OpenAt.values.where((o) => o.value == v).firstOrNull ?? OpenAt.bottom;
}

/// Chat preferences kept on this phone, read synchronously by the session
/// screen once [load] has run.
class ChatPrefs extends ChangeNotifier {
  static const openAtKey = 'chat.open_at';
  static const wrapCodeKey = 'chat.wrap_code';

  OpenAt openAt = OpenAt.bottom;

  /// Whether code blocks break long lines at the edge of the screen. Off
  /// keeps each line whole and scrolls the block sideways, which is what
  /// aligned output (a table drawn in text, a diff) needs.
  bool wrapCode = true;

  Future<void> load() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      openAt = OpenAt.byValue(prefs.getString(openAtKey));
      wrapCode = prefs.getBool(wrapCodeKey) ?? true;
      notifyListeners();
    } catch (_) {}
  }

  Future<void> setWrapCode(bool v) async {
    if (v == wrapCode) return;
    wrapCode = v;
    notifyListeners();
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(wrapCodeKey, v);
    } catch (_) {}
  }

  Future<void> setOpenAt(OpenAt v) async {
    if (v == openAt) return;
    openAt = v;
    notifyListeners();
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(openAtKey, v.value);
    } catch (_) {}
  }
}

/// Whether notifications say which session and machine they are about.
///
/// On by default: a push is encrypted for this phone alone, so the names are
/// only ever read here. Off keeps them off the lock screen.
class NoticePrefs extends ChangeNotifier {
  static const namesKey = 'notify.names';

  bool names = true;

  /// Called with the new value after a change, and once after [load].
  void Function(bool names)? onChanged;

  Future<void> load() async {
    names = await readNames();
    notifyListeners();
    onChanged?.call(names);
  }

  Future<void> setNames(bool v) async {
    if (v == names) return;
    names = v;
    notifyListeners();
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(namesKey, v);
    } catch (_) {}
    onChanged?.call(v);
  }

  /// The stored choice, for code that runs without this object: the push
  /// handler runs in an isolate of its own while the app is closed.
  static Future<bool> readNames() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.reload();
      return prefs.getBool(namesKey) ?? true;
    } catch (_) {
      return true;
    }
  }
}
