import UserNotifications

/// Rewrites a push before iOS shows it.
///
/// The relay cannot read a push: it forwards ciphertext with a fixed alert
/// ("A session needs your attention"). With the app closed nothing else runs
/// on the phone, so this extension opens the ciphertext with the keys the app
/// left for it and puts the real text in the alert. It uses no network and
/// keeps nothing. Whenever it cannot open the push (no key, a phone not yet
/// unlocked since it started, a changed payload) the fixed alert is shown
/// unchanged.
final class NotificationService: UNNotificationServiceExtension {
    private var deliver: ((UNNotificationContent) -> Void)?
    private var content: UNMutableNotificationContent?

    override func didReceive(
        _ request: UNNotificationRequest,
        withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void
    ) {
        guard let content = request.content.mutableCopy() as? UNMutableNotificationContent else {
            contentHandler(request.content)
            return
        }
        deliver = contentHandler
        self.content = content
        if let ct = content.userInfo["ct"] as? String,
           let shared = PushSharedStore.read(),
           let notice = PushNotice.open(ct: ct, keys: shared.keyData) {
            let text = NoticeText.push(kind: notice.kind, title: notice.title, machine: notice.machine, names: shared.names)
            content.title = text.title
            content.body = text.body
            // One stack per session, the same one the app's own notifications use.
            if let session = notice.session, !session.isEmpty {
                content.threadIdentifier = session
            }
        }
        contentHandler(content)
    }

    override func serviceExtensionTimeWillExpire() {
        if let deliver, let content { deliver(content) }
    }
}
