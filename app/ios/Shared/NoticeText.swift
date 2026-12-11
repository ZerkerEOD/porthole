import Foundation

/// What a notification says for a push notice. The same wording as
/// `app/lib/notice_text.dart`; `proto/testdata/notice_text.json` is checked
/// against both.
struct NoticeText: Equatable {
    let title: String
    let body: String

    /// The title of a notification that names no session.
    static let namelessTitle = "Porthole"

    /// With `names` the session title and the machine lead; without, nothing
    /// in the text says which session or machine it is.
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
        return NoticeText(title: where_.isEmpty ? name : name + " · " + where_, body: what)
    }
}
