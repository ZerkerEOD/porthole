import Foundation

/// What a push says once it is open: the JSON the daemon sealed
/// (`push.Notification` in `daemon/internal/push`).
struct PushNotice: Decodable, Equatable {
    /// `permission`, `input`, `done` or `error`.
    let kind: String
    /// The session it is about, as the app keys sessions.
    let session: String?
    /// The session's title, cut to 80 bytes by the daemon.
    let title: String?
    /// The name the daemon gives its machine.
    let machine: String?

    enum CodingKeys: String, CodingKey {
        case kind = "k"
        case session = "s"
        case title = "t"
        case machine = "d"
    }

    /// Opens `ct` (base64url) with the first of `keys` that fits. A phone
    /// paired with several machines holds a key for each.
    static func open(ct: String, keys: [Data]) -> PushNotice? {
        guard let sealed = Data(base64URL: ct) else { return nil }
        for key in keys {
            guard let plain = PushEnvelope.open(sealed: sealed, key: key) else { continue }
            if let notice = try? JSONDecoder().decode(PushNotice.self, from: plain) { return notice }
        }
        return nil
    }
}
