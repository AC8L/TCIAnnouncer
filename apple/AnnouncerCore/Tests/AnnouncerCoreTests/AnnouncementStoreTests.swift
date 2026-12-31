import XCTest
import AnnouncerCore

final class AnnouncementStoreTests: XCTestCase {
    private var suiteName = ""
    private var defaults: UserDefaults!

    override func setUpWithError() throws {
        suiteName = "AnnouncerCoreTests-\(UUID().uuidString)"
        defaults = try XCTUnwrap(UserDefaults(suiteName: suiteName))
    }

    override func tearDown() {
        defaults.removePersistentDomain(forName: suiteName)
    }

    private func entry(id: String = "", name: String = "FLEX", host: String = "localhost",
                       port: Int = 40001, enabled: Bool = true) -> Announcement {
        Announcement(id: id, name: name, host: host, port: port, enabled: enabled)
    }

    func testRoundTrip() {
        let list = [entry(id: "1a2b3c4d"), entry(id: "00000001", name: "Pi", host: "192.168.1.50", enabled: false)]
        AnnouncementStore(defaults: defaults).save(list)
        XCTAssertEqual(AnnouncementStore(defaults: defaults).load(), list)
    }

    func testStoredValueIsAJSONString() throws {
        AnnouncementStore(defaults: defaults).save([entry(id: "1a2b3c4d")])
        XCTAssertEqual(AnnouncementStore.defaultsKey, "announcements.v1")
        let stored = try XCTUnwrap(defaults.object(forKey: "announcements.v1") as? String)
        let array = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(stored.utf8)) as? [[String: Any]])
        XCTAssertEqual(array.count, 1)
        XCTAssertEqual(array.first?["id"] as? String, "1a2b3c4d")
    }

    func testMissingOrUnreadableValueLoadsAsEmpty() {
        let store = AnnouncementStore(defaults: defaults)
        XCTAssertEqual(store.load(), [])
        defaults.set("{not json", forKey: AnnouncementStore.defaultsKey)
        XCTAssertEqual(store.load(), [])
    }

    func testValidatedTrimsAndAssignsAnID() throws {
        let stored = try validated(entry(name: "  FLEX  ", host: " 192.168.1.50 "), among: [])
        XCTAssertEqual(stored.name, "FLEX")
        XCTAssertEqual(stored.host, "192.168.1.50")
        XCTAssertNotNil(stored.id.range(of: "^[0-9a-f]{8}$", options: .regularExpression), stored.id)
    }

    func testEmptyHostIsStoredAsLocalhost() throws {
        for host in ["", "  ", "[]"] {
            XCTAssertEqual(try validated(entry(host: host), among: []).host, "localhost", host)
        }
    }

    func testExistingIDIsKept() throws {
        XCTAssertEqual(try validated(entry(id: "1a2b3c4d"), among: []).id, "1a2b3c4d")
    }

    private func assertRefused(_ draft: Announcement, among existing: [Announcement],
                               field: ValidationError.Field, contains word: String = "",
                               file: StaticString = #filePath, line: UInt = #line) {
        XCTAssertThrowsError(try validated(draft, among: existing), file: file, line: line) { error in
            guard let error = error as? ValidationError else {
                return XCTFail("not a ValidationError: \(error)", file: file, line: line)
            }
            XCTAssertEqual(error.field, field, file: file, line: line)
            XCTAssertFalse(error.message.isEmpty, file: file, line: line)
            XCTAssertTrue(word.isEmpty || error.message.contains(word), error.message, file: file, line: line)
            XCTAssertEqual(error.localizedDescription, error.message, file: file, line: line)
        }
    }

    func testDuplicateNameIsRefusedWithoutCase() throws {
        let existing = [entry(id: "1a2b3c4d", name: "FLEX")]
        assertRefused(entry(name: "flex", port: 40002), among: existing, field: .name, contains: "already")
        // An entry may keep its own name.
        XCTAssertEqual(try validated(entry(id: "1a2b3c4d", name: "flex"), among: existing).name, "flex")
    }

    func testBadFieldsAreNamed() {
        assertRefused(entry(name: " "), among: [], field: .name)
        assertRefused(entry(host: "bad host"), among: [], field: .host)
        assertRefused(entry(port: 0), among: [], field: .port)
    }

    func testLimit() throws {
        XCTAssertEqual(maxAnnouncements, 16)
        var list: [Announcement] = []
        for i in 1...16 {
            list.append(try validated(entry(name: "server \(i)"), among: list))
        }
        XCTAssertEqual(Set(list.map(\.id)).count, 16)
        assertRefused(entry(name: "one more"), among: list, field: ValidationError.Field.none, contains: "16")
        // A full list can still be edited.
        XCTAssertNoThrow(try validated(list[3], among: list))
    }
}
