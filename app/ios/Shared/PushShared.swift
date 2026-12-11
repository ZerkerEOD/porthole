import Foundation
import Security

/// What the app leaves for the notification service extension.
///
/// The extension runs while the app is closed and cannot read the app's own
/// storage, so the app keeps a copy of what it needs in one keychain item in
/// an access group the two share (`keychain-access-groups` in both
/// entitlements files). The item can be read after the first unlock since the
/// phone started, which is what lets a push be opened while the screen is
/// locked, and it never leaves this device.
struct PushShared: Codable, Equatable {
    /// The push keys of the paired machines, each 32 bytes, base64.
    var keys: [String]
    /// "Show session names in notifications".
    var names: Bool

    /// A push key is 32 bytes (XChaCha20-Poly1305).
    static let keySize = 32

    var keyData: [Data] { keys.compactMap { Data(base64Encoded: $0) }.filter { $0.count == PushShared.keySize } }
}

enum PushSharedStore {
    /// The shared group's name after the team prefix. Any name under the
    /// team's prefix works, so a build under another bundle id can keep it.
    static let groupName = "io.zerkersec.porthole.push"
    static let service = "io.zerkersec.porthole.push"
    static let account = "extension.v1"

    /// Reads the item. No group is named: the search covers every group the
    /// caller is entitled to, and the extension's only one is the shared one.
    static func read() -> PushShared? {
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: account,
            kSecReturnData: true,
            kSecMatchLimit: kSecMatchLimitOne,
        ]
        var out: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &out) == errSecSuccess, let data = out as? Data else { return nil }
        return try? JSONDecoder().decode(PushShared.self, from: data)
    }

    /// Writes the item into the shared group. Returns the keychain's status.
    @discardableResult
    static func write(_ value: PushShared) -> OSStatus {
        guard let group = sharedGroup(), let data = try? JSONEncoder().encode(value) else { return errSecParam }
        let item: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: account,
            kSecAttrAccessGroup: group,
        ]
        let fresh: [CFString: Any] = [
            kSecValueData: data,
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let status = SecItemUpdate(item as CFDictionary, fresh as CFDictionary)
        if status != errSecItemNotFound { return status }
        return SecItemAdd(item.merging(fresh) { $1 } as CFDictionary, nil)
    }

    /// `<team prefix>.<groupName>`. Code does not know the prefix, so it is
    /// taken from Info.plist, where the build writes `$(AppIdentifierPrefix)`,
    /// and failing that read off the group the keychain files a probe item
    /// under: the app's own group, `<team prefix>.<bundle id>`.
    static func sharedGroup() -> String? {
        if let prefix = Bundle.main.object(forInfoDictionaryKey: "AppIdentifierPrefix") as? String, isTeamPrefix(prefix) {
            return prefix + groupName
        }
        let probe: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: "team-prefix-probe",
            kSecReturnAttributes: true,
        ]
        var out: CFTypeRef?
        var status = SecItemCopyMatching(probe as CFDictionary, &out)
        if status == errSecItemNotFound {
            var add = probe
            add[kSecAttrAccessible] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            status = SecItemAdd(add as CFDictionary, &out)
        }
        guard status == errSecSuccess,
              let attrs = out as? [CFString: Any],
              let group = attrs[kSecAttrAccessGroup] as? String
        else { return nil }
        if let dot = group.firstIndex(of: "."), isTeamPrefix(String(group[...dot])) {
            return String(group[...dot]) + groupName
        }
        // A build signed by no team (the simulator): groups carry no prefix.
        return groupName
    }

    /// A team prefix is ten letters and digits and a dot, as in `7TR3QAL8DC.`.
    static func isTeamPrefix(_ s: String) -> Bool {
        s.count == 11 && s.hasSuffix(".") && s.dropLast().allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber) }
    }
}
