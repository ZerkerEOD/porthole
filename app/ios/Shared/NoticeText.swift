import Foundation

/// What a notification says for a push notice. The same wording as
/// `app/lib/notice_text.dart`; `proto/testdata/notice_text.json` is checked
/// against both.
struct NoticeText: Equatable {
    let title: String
    let body: String
    /// The line under the title: the machine the session runs on, or empty.
    var subtitle: String = ""
    /// What the phone stacks the notification with: one stack per machine,
    /// so the notices of several sessions fold into one group that the
    /// subtitle names.
    var thread: String = NoticeText.namelessThread

    /// The title of a notification that names no session.
    static let namelessTitle = "Porthole"

    /// The stack of a notification that names no machine.
    static let namelessThread = "porthole"

    /// The stack for the notifications of a machine, by the name its daemon
    /// gives it.
    static func machineThread(_ machine: String?) -> String {
        guard let machine, !machine.isEmpty else { return namelessThread }
        return "porthole.machine." + machine
    }

    /// With `names` the session title leads and the machine has the line
    /// under it; without, nothing in the text says which session or machine
    /// it is, and every notice is in the one unnamed stack.
    static func push(kind: String, title: String?, machine: String?, names: Bool) -> NoticeText {
        let what: String
        switch kind {
        case "permission": what = "needs a permission approval"
        case "input": what = "is waiting for your input"
        case "error": what = "hit an error"
        default: what = "finished and is waiting for you"
        }
        guard names else { return NoticeText(title: namelessTitle, body: "A session " + what) }
        let name = (title ?? "").isEmpty ? "Session" : title!
        let where_ = machine ?? ""
        return NoticeText(title: name, body: what, subtitle: where_, thread: machineThread(where_))
    }
}
