import CryptoKit
import Foundation

/// Opens the envelope the daemon seals a push notice in:
/// `nonce (24 bytes) || XChaCha20-Poly1305(key, nonce, plaintext)`, with no
/// associated data. It mirrors `daemon/internal/push` and
/// `app/lib/push_crypto.dart`; `proto/testdata/push_vectors.json` is checked
/// against all three (here by `SharedCheck/main.swift`).
///
/// CryptoKit has ChaCha20-Poly1305 with a 12-byte nonce but not the XChaCha
/// form. XChaCha is that cipher with a subkey from HChaCha20 over the first 16
/// nonce bytes, and a 12-byte nonce of four zero bytes and the last 8.
enum PushEnvelope {
    static let keySize = 32
    static let nonceSize = 24
    static let tagSize = 16

    /// The plaintext, or nil when the key is not the one that sealed it or
    /// the bytes were changed.
    static func open(sealed: Data, key: Data) -> Data? {
        guard key.count == keySize, sealed.count >= nonceSize + tagSize else { return nil }
        let bytes = [UInt8](sealed)
        let subkey = hchacha20(key: [UInt8](key), nonce: Array(bytes[0..<16]))
        let nonce = [UInt8](repeating: 0, count: 4) + bytes[16..<nonceSize]
        let body = bytes[nonceSize..<(bytes.count - tagSize)]
        let tag = bytes[(bytes.count - tagSize)...]
        do {
            let box = try ChaChaPoly.SealedBox(
                nonce: ChaChaPoly.Nonce(data: Data(nonce)),
                ciphertext: Data(body),
                tag: Data(tag))
            return try ChaChaPoly.open(box, using: SymmetricKey(data: Data(subkey)))
        } catch {
            return nil
        }
    }

    /// HChaCha20 (draft-irtf-cfrg-xchacha, section 2.2): 20 rounds of the
    /// ChaCha permutation over the constants, a 32-byte key and a 16-byte
    /// nonce; the first and last rows of the result are the subkey.
    static func hchacha20(key: [UInt8], nonce: [UInt8]) -> [UInt8] {
        precondition(key.count == 32 && nonce.count == 16)
        func word(_ b: [UInt8], _ i: Int) -> UInt32 {
            UInt32(b[i]) | UInt32(b[i + 1]) << 8 | UInt32(b[i + 2]) << 16 | UInt32(b[i + 3]) << 24
        }
        var x: [UInt32] = [0x6170_7865, 0x3320_646e, 0x7962_2d32, 0x6b20_6574]
        for i in 0..<8 { x.append(word(key, i * 4)) }
        for i in 0..<4 { x.append(word(nonce, i * 4)) }
        func rotl(_ v: UInt32, _ n: UInt32) -> UInt32 { (v << n) | (v >> (32 - n)) }
        func quarter(_ a: Int, _ b: Int, _ c: Int, _ d: Int) {
            x[a] = x[a] &+ x[b]; x[d] = rotl(x[d] ^ x[a], 16)
            x[c] = x[c] &+ x[d]; x[b] = rotl(x[b] ^ x[c], 12)
            x[a] = x[a] &+ x[b]; x[d] = rotl(x[d] ^ x[a], 8)
            x[c] = x[c] &+ x[d]; x[b] = rotl(x[b] ^ x[c], 7)
        }
        for _ in 0..<10 {
            quarter(0, 4, 8, 12); quarter(1, 5, 9, 13); quarter(2, 6, 10, 14); quarter(3, 7, 11, 15)
            quarter(0, 5, 10, 15); quarter(1, 6, 11, 12); quarter(2, 7, 8, 13); quarter(3, 4, 9, 14)
        }
        var out = [UInt8]()
        out.reserveCapacity(32)
        for i in [0, 1, 2, 3, 12, 13, 14, 15] {
            let w = x[i]
            out.append(UInt8(truncatingIfNeeded: w))
            out.append(UInt8(truncatingIfNeeded: w >> 8))
            out.append(UInt8(truncatingIfNeeded: w >> 16))
            out.append(UInt8(truncatingIfNeeded: w >> 24))
        }
        return out
    }
}

extension Data {
    /// Decodes base64url with or without padding, as the relay passes `ct`.
    init?(base64URL text: String) {
        var s = text.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        while s.count % 4 != 0 { s.append("=") }
        self.init(base64Encoded: s)
    }
}
