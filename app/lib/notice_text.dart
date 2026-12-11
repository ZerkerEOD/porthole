/// What a notification says.
///
/// One place for every notification the app shows, so the "Show session
/// names" choice means the same everywhere. The iOS notification service
/// extension writes the same text for a push that arrives while the app is
/// closed (ios/Shared/NoticeText.swift); proto/testdata/notice_text.json is
/// checked against both.
library;

class NoticeText {
  const NoticeText(this.title, this.body);
  final String title, body;
}

/// The title of a notification that names no session.
const namelessTitle = 'Porthole';

/// Text for a push notice of [kind] (`permission`, `input`, `done`,
/// `error`). With [names] the session title and the machine lead; without,
/// nothing on the lock screen says which session or machine it is.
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
  return NoticeText(m.isEmpty ? t : '$t · $m', what);
}

/// Text for a notice raised while the app is connected, where more is known
/// than a push carries. [detail] is the line shown with names on (for
/// example "Wants to run Bash"); [kind] picks the nameless line.
NoticeText liveNoticeText({required String kind, required String title, required String machine, required String detail, required bool names}) {
  if (!names) return pushNoticeText(kind: kind, names: false);
  return NoticeText('$title · $machine', detail);
}
