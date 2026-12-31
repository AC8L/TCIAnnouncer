import XCTest
@testable import AnnouncerCore

/// Runs against the system's real Bonjour, so only when TCIA_MDNS_TEST=1.
@MainActor
final class DNSSDPublisherTests: XCTestCase {
    private var cleanups: [() -> Void] = []

    override func setUp() async throws {
        try XCTSkipUnless(ProcessInfo.processInfo.environment["TCIA_MDNS_TEST"] == "1",
                          "needs a real mDNS daemon: set TCIA_MDNS_TEST=1")
    }

    override func tearDown() async throws {
        cleanups.forEach { $0() }
        cleanups = []
    }

    func testLocal() async throws {
        let name = randomName()
        let publication = publish(name, 40001, .local)

        let (announced, hostTarget) = try await publication.announced()
        XCTAssertEqual(announced, name)
        XCTAssertFalse(hostTarget.isEmpty)
        let listed = await DNSSDTestBrowser.browse(for: 2)
        XCTAssertTrue(listed.contains(name))
        let resolved = await DNSSDTestBrowser.resolve(instance: name)
        XCTAssertEqual(resolved?.port, 40001)
        XCTAssertEqual(resolved?.hostTarget.lowercased(), hostTarget + ".")
    }

    func testIP() async throws {
        let name = randomName()
        let publication = publish(name, 40001, try classifyHost("192.0.2.10"))

        let (_, hostTarget) = try await publication.announced()
        XCTAssertEqual(hostTarget, "tci-192-0-2-10.local")
        let resolved = await DNSSDTestBrowser.resolve(instance: name)
        XCTAssertEqual(resolved?.hostTarget, "tci-192-0-2-10.local.")
        XCTAssertEqual(resolved?.port, 40001)
        let address = await DNSSDTestBrowser.address(of: "tci-192-0-2-10.local")
        XCTAssertEqual(address, "192.0.2.10")
    }

    func testIPv6() async throws {
        let name = randomName()
        let publication = publish(name, 40001, try classifyHost("2001:db8::10"))

        _ = try await publication.announced()
        let resolved = await DNSSDTestBrowser.resolve(instance: name)
        XCTAssertEqual(resolved?.hostTarget, "tci-2001-db8--10.local.")
    }

    func testHostname() async throws {
        let name = randomName()
        let publication = publish(name, 40001, .hostname("radio.example.com"))

        let (_, hostTarget) = try await publication.announced()
        XCTAssertEqual(hostTarget, "radio.example.com")
        let resolved = await DNSSDTestBrowser.resolve(instance: name)
        XCTAssertEqual(resolved?.hostTarget, "radio.example.com.")
    }

    func testSharedAddress() async throws {
        let publisher = DNSSDPublisher()
        let target = try classifyHost("192.0.2.10")
        let secondName = randomName()
        let first = publish(randomName(), 40001, target, by: publisher)
        let second = publish(secondName, 40002, target, by: publisher)
        _ = try await first.announced()
        _ = try await second.announced()

        first.cancel()
        // Long enough for a wrongly withdrawn record to be gone.
        try await Task.sleep(nanoseconds: 2_000_000_000)
        let resolved = await DNSSDTestBrowser.resolve(instance: secondName)
        XCTAssertEqual(resolved?.port, 40002)
        let shared = await DNSSDTestBrowser.address(of: "tci-192-0-2-10.local")
        XCTAssertEqual(shared, "192.0.2.10")

        second.cancel()
        let deadline = Date().addingTimeInterval(3)
        var address: String? = "192.0.2.10"
        while address != nil, Date() < deadline {
            address = await DNSSDTestBrowser.address(of: "tci-192-0-2-10.local", timeout: 0.5)
        }
        XCTAssertNil(address)
    }

    func testNameCollisionIsRenamed() async throws {
        let name = randomName()
        let first = publish(name, 40001, .local)
        let (firstName, _) = try await first.announced()
        XCTAssertEqual(firstName, name)
        // The daemon takes some 0.3 s more before the name is firmly the first one's.
        try await Task.sleep(nanoseconds: 1_000_000_000)

        let second = publish(name, 40002, .local)
        let (secondName, _) = try await second.announced()
        XCTAssertNotEqual(secondName, name)
        XCTAssertTrue(secondName.hasPrefix(name), secondName)
        // The name shown is the one a client can use.
        let resolved = await DNSSDTestBrowser.resolve(instance: secondName)
        XCTAssertEqual(resolved?.port, 40002)
    }

    /// The daemon gives the name to the second when it comes right after the
    /// first was announced; some seconds later it withdraws the first and
    /// announces it again under another name.
    func testNameCollisionRightAfterAnnouncingRenamesTheFirst() async throws {
        let name = randomName()
        let first = publish(name, 40001, .local)
        _ = try await first.announced()
        let second = publish(name, 40002, .local)
        _ = try await second.announced()

        let deadline = Date().addingTimeInterval(8)
        while first.states.last == second.states.last, Date() < deadline {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        // Waits out the moment when the first has no name.
        let (firstName, _) = try await first.announced()
        let (secondName, _) = try await second.announced()
        XCTAssertNotEqual(firstName, secondName)
        XCTAssertTrue(firstName.hasPrefix(name), firstName)
        XCTAssertTrue(secondName.hasPrefix(name), secondName)
        let firstResolved = await DNSSDTestBrowser.resolve(instance: firstName)
        XCTAssertEqual(firstResolved?.port, 40001)
        let secondResolved = await DNSSDTestBrowser.resolve(instance: secondName)
        XCTAssertEqual(secondResolved?.port, 40002)
    }

    func testCancelWithdraws() async throws {
        let name = randomName()
        let publication = publish(name, 40001, .local)
        _ = try await publication.announced()

        publication.cancel()
        let states = publication.states
        try await Task.sleep(nanoseconds: 1_000_000_000)
        let listed = await DNSSDTestBrowser.browse(for: 2)
        XCTAssertFalse(listed.contains(name))
        XCTAssertEqual(publication.states, states, "nothing is reported after cancel")
    }

    func testRestartAll() async throws {
        let publisher = DNSSDPublisher()
        let localName = randomName()
        let ipName = randomName()
        let local = publish(localName, 40001, .local, by: publisher)
        let remote = publish(ipName, 40002, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await local.announced()
        _ = try await remote.announced()

        local.states = []
        remote.states = []
        publisher.restartAll()
        // The same names: our own old registrations are not a collision.
        let (localAgain, _) = try await local.announced()
        let (remoteAgain, _) = try await remote.announced()
        XCTAssertEqual(localAgain, localName)
        XCTAssertEqual(remoteAgain, ipName)
        let listed = await DNSSDTestBrowser.browse(for: 2)
        XCTAssertTrue(listed.isSuperset(of: [localName, ipName]))
        let address = await DNSSDTestBrowser.address(of: "tci-192-0-2-10.local")
        XCTAssertEqual(address, "192.0.2.10")
    }

    private func randomName() -> String {
        "tcia-test-" + String(format: "%08x", UInt32.random(in: .min ... .max))
    }

    private func publish(_ name: String, _ port: Int, _ target: AnnounceTarget,
                         by publisher: DNSSDPublisher = DNSSDPublisher()) -> Publication {
        let publication = Publication(ServiceSpec(instance: name, port: port, target: target), by: publisher)
        cleanups.append { publication.cancel() }
        return publication
    }
}

/// One publication and the states it has reported.
@MainActor
private final class Publication {
    var states: [PublishState] = []
    private let publisher: DNSSDPublisher
    private var token: UUID?

    init(_ spec: ServiceSpec, by publisher: DNSSDPublisher) {
        self.publisher = publisher
        token = publisher.publish(spec) { [weak self] state in
            MainActor.assumeIsolated { self?.states.append(state) }
        }
        XCTAssertEqual(states, [], "nothing is reported from inside publish")
    }

    func cancel() {
        token.map(publisher.cancel)
        token = nil
    }

    /// Waits up to 8 s for `.announced`.
    func announced() async throws -> (name: String, hostTarget: String) {
        for _ in 0..<160 {
            switch states.last {
            case .announced(let name, let hostTarget): return (name, hostTarget)
            case .failed(let message): throw PublishFailed(message: message)
            case .starting, nil: try await Task.sleep(nanoseconds: 50_000_000)
            }
        }
        throw PublishFailed(message: "not announced within 8 s")
    }
}

private struct PublishFailed: Error {
    let message: String
}
