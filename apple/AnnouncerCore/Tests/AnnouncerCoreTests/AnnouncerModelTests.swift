import XCTest
@testable import AnnouncerCore

@MainActor
final class AnnouncerModelTests: XCTestCase {
    private var suiteName = ""
    private var store: AnnouncementStore!
    private var publisher: FakePublisher!

    override func setUp() async throws {
        suiteName = "AnnouncerModelTests.\(UUID().uuidString)"
        store = AnnouncementStore(defaults: try XCTUnwrap(UserDefaults(suiteName: suiteName)))
        publisher = FakePublisher()
    }

    override func tearDown() async throws {
        UserDefaults.standard.removePersistentDomain(forName: suiteName)
    }

    private let flex = Draft(name: "FLEX", host: "192.168.1.50", port: "40001")
    private let commonRadio = TCIInfo(protocolName: "CommonRadio", version: "2.1", device: "FLEX-6700")

    private func makeModel(
        detect: @escaping () async -> [FoundServer] = { [] },
        probe: @escaping (String, Int) async throws -> TCIInfo = { _, _ in throw TCIProbeError.notTCI }
    ) -> AnnouncerModel {
        AnnouncerModel(store: store, publisher: publisher, machineName: "Mac", detect: detect, probe: probe)
    }

    func testStartPublishesEnabledOnly() {
        store.save([
            Announcement(id: "a", name: "A", host: "localhost", port: 40001, enabled: true),
            Announcement(id: "b", name: "B", host: "radio.example.com", port: 50001, enabled: false),
        ])
        let model = makeModel()
        XCTAssertEqual(publisher.published, [])

        model.start()
        model.start()
        XCTAssertEqual(publisher.published.map(\.spec), [ServiceSpec(instance: "A", port: 40001, target: .local)])
        XCTAssertEqual(model.status(for: "a").kind, .starting)
        XCTAssertEqual(model.status(for: "b").kind, .disabled)
    }

    func testAddValidatesSavesAndPublishes() throws {
        let model = makeModel()
        try model.add(flex)

        XCTAssertEqual(store.load(), model.announcements)
        XCTAssertEqual(model.announcements.count, 1)
        XCTAssertEqual(model.announcements.first?.enabled, true)
        let target = try classifyHost("192.168.1.50")
        XCTAssertEqual(publisher.published.map(\.spec), [ServiceSpec(instance: "FLEX", port: 40001, target: target)])

        XCTAssertThrowsError(try model.add(Draft(name: "flex", host: "", port: "40001"))) {
            XCTAssertEqual(($0 as? ValidationError)?.field, .name)
        }
        XCTAssertEqual(store.load().count, 1)
        XCTAssertEqual(publisher.published.count, 1)
    }

    func testAddBadPortText() {
        let model = makeModel()
        for port in ["abc", "", "40001x", "70000"] {
            XCTAssertThrowsError(try model.add(Draft(name: "A", host: "", port: port)), port) {
                XCTAssertEqual(($0 as? ValidationError)?.field, .port, port)
            }
        }
        XCTAssertEqual(model.announcements, [])
        XCTAssertNoThrow(try model.add(Draft(name: "A", host: "", port: " 40001 ")))
    }

    func testUpdateRepublishesOnlyOnChange() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        publisher.report(.announced(name: "FLEX", hostTarget: "tci-192-168-1-50.local"))

        // Written differently, announced the same.
        try model.update(id: id, Draft(name: " FLEX ", host: "[192.168.1.50]", port: "40001"))
        XCTAssertEqual(publisher.published.count, 1)
        XCTAssertEqual(publisher.cancelled, [])
        XCTAssertEqual(model.status(for: id).kind, .announcing)

        try model.update(id: id, Draft(name: "FLEX", host: "192.168.1.50", port: "40002"))
        // The old one goes first: otherwise it holds the name against the new one.
        XCTAssertEqual(publisher.calls, ["publish FLEX:40001", "cancel FLEX:40001", "publish FLEX:40002"])
        XCTAssertEqual(model.status(for: id).kind, .starting)
        XCTAssertEqual(store.load().map(\.port), [40002])

        XCTAssertThrowsError(try model.update(id: id, Draft(name: "FLEX", host: "a b", port: "40002"))) {
            XCTAssertEqual(($0 as? ValidationError)?.field, .host)
        }
        XCTAssertEqual(publisher.published.count, 2)
    }

    func testUpdateOfDisabledDoesNotPublish() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        model.setEnabled(id: id, false)
        try model.update(id: id, Draft(name: "FLEX", host: "", port: "40002"))
        XCTAssertEqual(publisher.published.count, 1)
        XCTAssertEqual(model.status(for: id).kind, .disabled)
        XCTAssertFalse(store.load()[0].enabled)
    }

    func testSetEnabledOffCancels() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        let token = publisher.published[0].token

        model.setEnabled(id: id, false)
        XCTAssertEqual(publisher.cancelled, [token])
        XCTAssertEqual(model.status(for: id), EntryStatus(kind: .disabled, announcedName: "", target: "", error: ""))
        XCTAssertFalse(store.load()[0].enabled)

        model.setEnabled(id: id, true)
        XCTAssertEqual(publisher.published.count, 2)
        XCTAssertEqual(model.status(for: id).kind, .starting)
        XCTAssertTrue(store.load()[0].enabled)
    }

    func testDeleteCancelsAndSaves() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        model.delete(id: id)
        XCTAssertEqual(publisher.cancelled, [publisher.published[0].token])
        XCTAssertEqual(model.announcements, [])
        XCTAssertEqual(store.load(), [])
        XCTAssertNil(model.statuses[id])
    }

    func testStatusFollowsState() throws {
        let model = makeModel()
        try model.add(Draft(name: "A", host: "", port: "40001"))
        let id = model.announcements[0].id

        publisher.report(.announced(name: "A (2)", hostTarget: "mac.local"))
        XCTAssertEqual(model.status(for: id),
                       EntryStatus(kind: .announcing, announcedName: "A (2)", target: "mac.local:40001", error: ""))
        publisher.report(.failed("x"))
        XCTAssertEqual(model.status(for: id), EntryStatus(kind: .error, announcedName: "", target: "", error: "x"))
        publisher.report(.starting)
        XCTAssertEqual(model.status(for: id).kind, .starting)
    }

    func testLateStateAfterDeleteIsIgnored() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        model.delete(id: id)
        publisher.report(.failed("late"))
        XCTAssertNil(model.statuses[id])
    }

    func testLateStateOfReplacedPublicationIsIgnored() throws {
        let model = makeModel()
        try model.add(flex)
        let id = model.announcements[0].id
        try model.update(id: id, Draft(name: "FLEX", host: "192.168.1.50", port: "40002"))
        publisher.published[0].onState(.failed("late"))
        XCTAssertEqual(model.status(for: id).kind, .starting)
    }

    func testPrefill() async throws {
        let found = FoundServer(port: 40001, info: commonRadio, loopbackOnly: false)
        let model = makeModel(detect: { [found] })
        XCTAssertNil(model.prefill)

        await model.refreshDetection()
        XCTAssertEqual(model.detected, [found])
        XCTAssertEqual(model.prefill?.draft, Draft(name: "FLEX-6700 on Mac", host: "localhost", port: "40001"))
        XCTAssertEqual(model.prefill?.found, found)

        try model.add(flex)
        XCTAssertNotNil(model.prefill, "another machine's port 40001 is not this one's")

        try model.add(Draft(name: "Mine", host: "127.0.0.1", port: "40001"))
        XCTAssertNil(model.prefill)
    }

    func testTest() async throws {
        var probed: [String] = []
        let info = commonRadio
        let model = makeModel(probe: { host, port in
            probed.append("\(host) \(port)")
            return info
        })

        let result = try await model.test(Draft(name: "", host: "192.168.1.50", port: "40001")).get()
        XCTAssertEqual(result.info, info)
        XCTAssertEqual(result.suggestedName, "FLEX-6700 at 192.168.1.50")
        _ = await model.test(Draft(name: "", host: "", port: "40001"))
        _ = await model.test(Draft(name: "", host: "flexpad", port: "50001"))
        XCTAssertEqual(probed, ["192.168.1.50 40001", "127.0.0.1 40001", "flexpad.local 50001"])

        let badHost = await model.test(Draft(name: "", host: "192.168.1", port: "40001"))
        XCTAssertEqual(failure(of: badHost)?.field, .host)
        let badPort = await model.test(Draft(name: "", host: "", port: "abc"))
        XCTAssertEqual(failure(of: badPort)?.field, .port)
        XCTAssertEqual(probed.count, 3, "bad input is not probed")

        let notTCI = await makeModel().test(Draft(name: "", host: "", port: "40001"))
        XCTAssertEqual(failure(of: notTCI)?.message.contains("not a TCI server"), true)
        XCTAssertEqual(publisher.published, [])
    }

    func testRestartPublishing() {
        makeModel().restartPublishing()
        XCTAssertEqual(publisher.calls, ["restartAll"])
    }

    func testNetworkChangeRechecksInterfaces() async throws {
        let model = makeModel()
        XCTAssertEqual(publisher.rechecks, 0)
        model.start()
        // The system reports the present network right after the start.
        for _ in 0..<100 where publisher.rechecks == 0 {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertGreaterThan(publisher.rechecks, 0)
        withExtendedLifetime(model) {}
    }

    private func failure<T>(of result: Result<T, ValidationError>) -> ValidationError? {
        if case .failure(let error) = result { return error }
        return nil
    }
}

/// Records what the model asks for; the test fires the states.
private final class FakePublisher: ServicePublishing {
    struct Publication: Equatable {
        let token: UUID
        let spec: ServiceSpec
        let onState: (PublishState) -> Void

        static func == (a: Self, b: Self) -> Bool { a.token == b.token }
    }

    private(set) var published: [Publication] = []
    private(set) var cancelled: [UUID] = []
    private(set) var calls: [String] = []
    private(set) var rechecks = 0

    func publish(_ spec: ServiceSpec, onState: @escaping (PublishState) -> Void) -> UUID {
        let publication = Publication(token: UUID(), spec: spec, onState: onState)
        published.append(publication)
        calls.append("publish \(spec.instance):\(spec.port)")
        return publication.token
    }

    func cancel(_ token: UUID) {
        cancelled.append(token)
        if let spec = published.first(where: { $0.token == token })?.spec {
            calls.append("cancel \(spec.instance):\(spec.port)")
        }
    }

    func restartAll() {
        calls.append("restartAll")
    }

    func recheckInterfaces() {
        rechecks += 1
    }

    /// Fires a state of the latest publication.
    func report(_ state: PublishState) {
        published.last?.onState(state)
    }
}
