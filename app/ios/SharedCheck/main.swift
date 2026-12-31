// Checks the Swift code the notification service extension runs against the
// vectors the daemon and the app are checked against. Run on a Mac:
//
//   cd app/ios && swiftc -O Shared/PushEnvelope.swift Shared/PushNotice.swift \
//     Shared/NoticeText.swift Shared/PushShared.swift SharedCheck/main.swift -o /tmp/push-check \
//     && /tmp/push-check ../../proto/testdata
//
// Jenkinsfile.mobile runs it before every iOS build. It is not part of the app.
import Foundation

struct Vector: Decodable { let name, key, plaintext, sealed: String }
struct Bad: Decodable { let name, key, sealed: String }
struct Vectors: Decodable { let valid: [Vector]; let invalid: [Bad] }
struct TextCase: Decodable {
    let kind, title, machine: String
    let names: Bool
    let want_title, want_subtitle, want_body, want_thread: String
}
struct TextCases: Decodable { let cases: [TextCase] }

func unhex(_ s: String) -> Data {
    var out = Data()
    var i = s.startIndex
    while i < s.endIndex {
        let j = s.index(i, offsetBy: 2)
        out.append(UInt8(s[i..<j], radix: 16)!)
        i = j
    }
    return out
}

var failures = 0
func check(_ ok: Bool, _ what: String) {
    if !ok {
        failures += 1
        print("FAIL: \(what)")
    }
}

let dir = URL(fileURLWithPath: CommandLine.arguments.count > 1 ? CommandLine.arguments[1] : "../../proto/testdata")
let vectors = try JSONDecoder().decode(Vectors.self, from: Data(contentsOf: dir.appendingPathComponent("push_vectors.json")))
let texts = try JSONDecoder().decode(TextCases.self, from: Data(contentsOf: dir.appendingPathComponent("notice_text.json")))

// The test vector of draft-irtf-cfrg-xchacha, section 2.2.1.
let sub = PushEnvelope.hchacha20(
    key: [UInt8](unhex("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")),
    nonce: [UInt8](unhex("000000090000004a0000000031415927")))
check(Data(sub) == unhex("82413b4227b27bfed30e42508a877d73a0f9e4d58a74a853c12ec41326d3ecdc"), "HChaCha20 test vector")

check(vectors.valid.count >= 4 && vectors.invalid.count >= 4, "vector counts")
for v in vectors.valid {
    let sealed = Data(base64URL: v.sealed)
    check(sealed != nil, "\(v.name): base64url")
    let plain = sealed.flatMap { PushEnvelope.open(sealed: $0, key: unhex(v.key)) }
    check(plain == Data(v.plaintext.utf8), "\(v.name): opens to the sealed text")
    // The right key is found among others, as on a phone with several machines.
    let keys = [Data(repeating: 7, count: 32), unhex(v.key)]
    let notice = PushNotice.open(ct: v.sealed, keys: keys)
    check(notice != nil && !(notice!.kind.isEmpty), "\(v.name): decodes to a notice")
    check(PushNotice.open(ct: v.sealed, keys: [Data(repeating: 7, count: 32)]) == nil, "\(v.name): no key, no notice")
}
let second = PushNotice.open(ct: vectors.valid[1].sealed, keys: [unhex(vectors.valid[1].key)])
check(second?.title == "Überprüfung der Zahlen — 日本語のタイトル ✅" && second?.machine == "büro" && second?.session == "codex:01JAB" && second?.kind == "input", "text outside ASCII survives")
let untitled = PushNotice.open(ct: vectors.valid[2].sealed, keys: [unhex(vectors.valid[2].key)])
check(untitled != nil && untitled?.title == nil, "a notice without a title")
for v in vectors.invalid {
    let sealed = Data(base64URL: v.sealed) ?? Data()
    check(PushEnvelope.open(sealed: sealed, key: unhex(v.key)) == nil, "\(v.name): must not open")
}
check(PushNotice.open(ct: "not base64 !!", keys: [unhex(vectors.valid[0].key)]) == nil, "garbage ct")
check(PushEnvelope.open(sealed: Data(), key: unhex(vectors.valid[0].key)) == nil, "empty payload")
check(PushEnvelope.open(sealed: Data(base64URL: vectors.valid[0].sealed)!, key: Data(repeating: 1, count: 16)) == nil, "short key")

check(texts.cases.count > 8, "text case count")
for c in texts.cases {
    let t = NoticeText.push(kind: c.kind, title: c.title, machine: c.machine, names: c.names)
    check(t == NoticeText(title: c.want_title, body: c.want_body, subtitle: c.want_subtitle, thread: c.want_thread), "text for \(c.kind), names \(c.names): got \(t.title) / \(t.subtitle) / \(t.body) / \(t.thread)")
}
check(NoticeText.push(kind: "done", title: nil, machine: nil, names: true) == NoticeText(title: "Session", body: "finished and is waiting for you", subtitle: "", thread: "porthole"), "nil title and machine")
check(NoticeText.push(kind: "done", title: "a", machine: "desk", names: true).thread != NoticeText.push(kind: "done", title: "a", machine: "attic", names: true).thread, "two machines, two stacks")
check(NoticeText.push(kind: "done", title: "a", machine: "desk", names: true).thread == NoticeText.push(kind: "input", title: "b", machine: "desk", names: true).thread, "two sessions of a machine, one stack")

// What the app writes for the extension round-trips, and bad keys are dropped.
let shared = PushShared(keys: [unhex(vectors.valid[0].key).base64EncodedString(), "AAAA", "not base64"], names: false)
let again = try JSONDecoder().decode(PushShared.self, from: JSONEncoder().encode(shared))
check(again == shared && again.keyData == [unhex(vectors.valid[0].key)], "shared item round trip")

if failures > 0 {
    print("\(failures) check(s) failed")
    exit(1)
}
print("push checks passed: \(vectors.valid.count) valid and \(vectors.invalid.count) invalid vectors, \(texts.cases.count) text cases")
