import UserNotifications
import os

/// Why a push was or was not rewritten, for Console on the Mac. Never the
/// session, its title or the machine.
private let log = Logger(subsystem: "io.zerkersec.porthole.push", category: "extension")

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
        guard let ct = content.userInfo["ct"] as? String else {
            log.info("left as sent: not a sealed push")
            contentHandler(content)
            return
        }
        guard let shared = PushSharedStore.read() else {
            log.info("left as sent: nothing from the app to read (not unlocked since restart, or no machine paired)")
            contentHandler(content)
            return
        }
        if let notice = PushNotice.open(ct: ct, keys: shared.keyData) {
            log.info("opened: kind \(notice.kind, privacy: .public), names \(shared.names, privacy: .public)")
            let text = NoticeText.push(kind: notice.kind, title: notice.title, machine: notice.machine, names: shared.names)
            content.title = text.title
            content.subtitle = text.subtitle
            content.body = text.body
            // One stack per machine, the same one the app's own
            // notifications use; the subtitle says which machine.
            content.threadIdentifier = text.thread
        } else {
            log.info("left as sent: none of \(shared.keyData.count, privacy: .public) key(s) opens it")
        }
        contentHandler(content)
    }

    override func serviceExtensionTimeWillExpire() {
        if let deliver, let content { deliver(content) }
    }
}
