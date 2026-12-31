import XCTest
import AnnouncerCore

final class TargetTests: XCTestCase {
    private enum Expected {
        case local
        case ip(String, label: String)
        case hostname(String)
        case error
    }

    /// Every row of the spec §3 vector table.
    func testClassifyVectors() throws {
        let table: [(String, Expected)] = [
            ("", .local),
            (" localhost ", .local),
            ("LOCALHOST", .local),
            ("127.0.0.1", .local),
            ("127.5.6.7", .local),
            ("::1", .local),
            ("[::1]", .local),
            ("192.168.1.50", .ip("192.168.1.50", label: "tci-192-168-1-50")),
            ("fe80::1", .ip("fe80::1", label: "tci-fe80--1")),
            ("fe80::", .ip("fe80::", label: "tci-fe80--0")),
            ("2001:db8::", .ip("2001:db8::", label: "tci-2001-db8--0")),
            ("2001:DB8::10", .ip("2001:db8::10", label: "tci-2001-db8--10")),
            ("[2001:db8::10]", .ip("2001:db8::10", label: "tci-2001-db8--10")),
            ("::ffff:192.168.1.5", .ip("192.168.1.5", label: "tci-192-168-1-5")),
            ("flexpad", .hostname("flexpad.local")),
            ("Johns-iPad.local.", .hostname("johns-ipad.local")),
            ("radio.example.com", .hostname("radio.example.com")),
            ("fe80::1%en0", .error),
            ("0.0.0.0", .error),
            ("::", .error),
            ("192.168.1", .error),
            ("999.1.1.1", .error),
            ("bad host", .error),
            ("a..b", .error),
            ("-x.com", .error),
            ("x-.com", .error),
            ("http://x", .error),
            ("host:40001", .error),
            (String(repeating: "a", count: 64), .error),
            // further cases of the same rules
            ("192.168.001.001", .error),
            ("::ffff:127.0.0.1", .local),
            ("::ffff:0.0.0.0", .error),
            ("12345", .error),
            ("rádio", .error),
            (Array(repeating: String(repeating: "a", count: 63), count: 4).joined(separator: "."), .error),
            (String(repeating: "a", count: 63), .hostname(String(repeating: "a", count: 63) + ".local")),
        ]
        for (input, expected) in table {
            let result = Result { try classifyHost(input) }
            switch (expected, result) {
            case (.local, .success(.local)):
                break
            case let (.ip(text, label), .success(.ip(address))):
                XCTAssertEqual(address.text, text, input)
                XCTAssertEqual(address.proxyLabel, label, input)
                XCTAssertEqual(address.isIPv6, text.contains(":"), input)
                XCTAssertEqual(address.bytes.count, text.contains(":") ? 16 : 4, input)
            case let (.hostname(name), .success(.hostname(got))):
                XCTAssertEqual(got, name, input)
            case (.error, .failure(let error)):
                XCTAssertTrue(error is TargetError, input)
            default:
                XCTFail("\(input.debugDescription): got \(result)")
            }
        }
    }

    func testErrorsSayWhy() {
        for (input, word) in [("host:40001", "port"), ("[::1]:40001", "port"), ("fe80::1%en0", "zone"), ("192.168.1", "IP address")] {
            XCTAssertThrowsError(try classifyHost(input), input) { error in
                let message = (error as? TargetError)?.message ?? ""
                XCTAssertTrue(message.contains(word), "\(input): \(message)")
                XCTAssertEqual(error.localizedDescription, message)
            }
        }
    }

    func testNormalizeInstanceName() throws {
        XCTAssertEqual(try normalizeInstanceName("  FLEX  "), "FLEX")
        for bad in ["", "   ", String(repeating: "a", count: 64), "a\u{0}b", "a\nb", "a\r\nb", "FLEX.", "FLEX. ", "."] {
            XCTAssertThrowsError(try normalizeInstanceName(bad), bad.debugDescription)
        }
        for good in [String(repeating: "a", count: 63), "Rádio ü", "TCI at 192.168.1.50", ".a..b"] {
            XCTAssertEqual(try normalizeInstanceName(good), good)
        }
    }

    func testValidatePort() {
        for bad in [0, -1, 65536] {
            XCTAssertThrowsError(try validatePort(bad), "\(bad)")
        }
        for good in [1, 40001, 65535] {
            XCTAssertNoThrow(try validatePort(good), "\(good)")
        }
    }

    func testSuggestName() throws {
        let ip = try classifyHost("192.168.1.50")
        let table: [(String, AnnounceTarget, String, String)] = [
            ("FLEX-6700", .local, "Mac", "FLEX-6700 on Mac"),
            ("", .local, "Mac", "TCI on Mac"),
            ("FLEX-6700", .local, "", "FLEX-6700"),
            ("", ip, "Mac", "TCI at 192.168.1.50"),
            ("FLEX-6700", .hostname("johns-ipad.local"), "Mac", "FLEX-6700 at johns-ipad"),
            ("FL\u{0}EX\n\u{FFFD}", .local, "Mac", "FLEX on Mac"),
            ("\u{1}", .local, "Mac", "TCI on Mac"),
            ("Radio Inc.", .local, "", "Radio Inc"),
            (" . ", .local, "Mac", "TCI on Mac"),
            (String(repeating: "a", count: 55), ip, "", String(repeating: "a", count: 55) + " at 192"),
        ]
        for (device, target, machine, want) in table {
            XCTAssertEqual(suggestName(device: device, target: target, machine: machine), want)
        }
    }

    func testSuggestNameTruncatesOnCharacterBoundary() {
        // 40 two-byte characters: 31 of them fit in 63 bytes.
        let name = suggestName(device: String(repeating: "ü", count: 40), target: .local, machine: "Mac")
        XCTAssertEqual(name, String(repeating: "ü", count: 31))
        // The boundary is a Unicode scalar, not a grapheme: "e" stays when its accent does not fit.
        let split = suggestName(device: String(repeating: "a", count: 62) + "e\u{301}", target: .local, machine: "Mac")
        XCTAssertEqual(split, String(repeating: "a", count: 62) + "e")
        // No trailing space is left by the cut.
        let spaced = suggestName(device: String(repeating: "a", count: 62), target: .local, machine: "Mac")
        XCTAssertEqual(spaced, String(repeating: "a", count: 62))
    }

    func testLocalMachineName() {
        let start = Date()
        let name = localMachineName()
        XCTAssertLessThan(Date().timeIntervalSince(start), 1, "it is asked for on the main thread")
        XCTAssertFalse(name.isEmpty)
        XCTAssertFalse(name.contains("."), name)
    }

    func testShortHostname() {
        XCTAssertEqual(shortHostname("Mac.local"), "Mac")
        XCTAssertEqual(shortHostname("pi"), "pi")
        XCTAssertEqual(shortHostname(""), "")
    }
}
