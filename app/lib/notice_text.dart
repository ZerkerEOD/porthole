/// What a notification says.
///
/// One place for every notification the app shows, so the "Show session
/// names" choice means the same everywhere. The iOS notification service
/// extension writes the same text for a push that arrives while the app is
/// closed (ios/Shared/NoticeText.swift); proto/testdata/notice_text.json is
/// checked against both.
library;

class NoticeText {
  const NoticeText(this.title, this.body, {this.subtitle = '', this.thread = namelessThread});
  final String title, body;

  /// The line under the title: the machine the session runs on, or empty.
  final String subtitle;

  /// What the phone stacks the notification with: one stack per machine,
  /// so the notices of several sessions fold into one group that its
  /// [subtitle] names.
  final String thread;
}

/// The title of a notification that names no session.
const namelessTitle = 'Porthole';

/// The stack of a notification that names no machine.
const namelessThread = 'porthole';

/// The stack for the notifications of [machine], by the name its daemon
/// gives it: the one name both a push and the connected app know.
String machineThread(String? machine) => (machine == null || machine.isEmpty) ? namelessThread : 'porthole.machine.$machine';

/// Text for a push notice of [kind] (`permission`, `input`, `done`,
/// `error`). With [names] the session title leads and the machine has the
/// line under it; without, nothing on the lock screen says which session or
/// machine it is, and every notice is in the one unnamed stack.
NoticeText pushNoticeText({required String kind, String? title, String? machine, required bool names}) {
  final what = switch (kind) {
    'permission' => 'needs a permission approval',
    'input' => 'is waiting for your input',
    'error' => 'hit an error',
    _ => 'finished and is waiting for you',
  };
  if (!names) return NoticeText(namelessTitle, 'A session $what');
  final t = (title == null || title.isEmpty) ? 'Session' : title;
  final m = machine ?? '';
  return NoticeText(t, what, subtitle: m, thread: machineThread(m));
}

/// Text for a notice raised while the app is connected, where more is known
/// than a push carries. [detail] is the line shown with names on (for
/// example "Wants to run Bash"); [kind] picks the nameless line.
///
/// [machine] is the name the person sees for the machine (their own, when
/// they gave it one); [daemonName] is the name its daemon gives it, which
/// is what a push carries, so both land in the same stack.
NoticeText liveNoticeText({required String kind, required String title, required String machine, required String detail, required bool names, String? daemonName}) {
  if (!names) return pushNoticeText(kind: kind, names: false);
  return NoticeText(title, detail, subtitle: machine, thread: machineThread((daemonName ?? '').isEmpty ? machine : daemonName));
}
