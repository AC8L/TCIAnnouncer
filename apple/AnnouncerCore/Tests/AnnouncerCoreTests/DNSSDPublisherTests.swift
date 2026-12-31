import XCTest
import dnssd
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

    /// Only the address record is lost, the service itself stays registered.
    func testLostSharedConnectionIsReportedAndRecovers() async throws {
        let publisher = quickPublisher()
        let publication = publish(randomName(), 40001, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await publication.announced()

        publication.states = []
        publisher.breakSharedConnection()
        try await publication.failedThenAnnounced()
        let address = await DNSSDTestBrowser.address(of: "tci-192-0-2-10.local")
        XCTAssertEqual(address, "192.0.2.10")
    }

    func testConnectionLostWhileIdleIsReplaced() async throws {
        let publisher = DNSSDPublisher()
        let first = publish(randomName(), 40001, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await first.announced()
        first.cancel()
        publisher.breakSharedConnection()
        try await Task.sleep(nanoseconds: 500_000_000)

        let second = publish(randomName(), 40001, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await second.announced()
        XCTAssertFalse(second.hasFailed)
    }

    /// The new record finds the connection dead before the daemon library has said so.
    func testRecordOnDeadConnectionGetsANewOne() async throws {
        let publisher = quickPublisher()
        let first = publish(randomName(), 40001, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await first.announced()

        first.states = []
        publisher.breakSharedConnection()
        let second = publish(randomName(), 40002, try classifyHost("192.0.2.11"), by: publisher)
        _ = try await second.announced()
        XCTAssertFalse(second.hasFailed)
        try await first.failedThenAnnounced()
        for host in ["192.0.2.10", "192.0.2.11"] {
            let address = await DNSSDTestBrowser.address(of: "tci-\(host.replacingOccurrences(of: ".", with: "-")).local")
            XCTAssertEqual(address, host)
        }
    }

    func testLostServiceComesBackByItself() async throws {
        let publisher = quickPublisher()
        let name = randomName()
        let publication = publish(name, 40001, .local, by: publisher)
        let healthy = publish(randomName(), 40002, .local, by: publisher)
        _ = try await publication.announced()
        _ = try await healthy.announced()

        publication.states = []
        healthy.states = []
        publication.breakService()
        try await publication.failedThenAnnounced()
        let (announced, _) = try await publication.announced()
        XCTAssertEqual(announced, name)
        let listed = await DNSSDTestBrowser.browse(for: 2)
        XCTAssertTrue(listed.contains(name))
        XCTAssertEqual(healthy.states, [], "the others are left alone")
        XCTAssertEqual(publication.states.count, 3, "no more retries once it is back: \(publication.states)")
    }

    func testOtherFailuresAreNotRetriedAndALaterSuccessClearsThem() async throws {
        let publisher = quickPublisher()
        let name = randomName()
        let publication = publish(name, 40001, .local, by: publisher)
        _ = try await publication.announced()

        publication.states = []
        publication.simulateAnswer(error: DNSServiceErrorType(kDNSServiceErr_NameConflict), name: "")
        try await Task.sleep(nanoseconds: 1_200_000_000)
        XCTAssertEqual(publication.states.count, 1)
        XCTAssertTrue(publication.hasFailed)

        publication.states = []
        publication.simulateAnswer(error: DNSServiceErrorType(kDNSServiceErr_NoError), name: name)
        let (announced, _) = try await publication.announced()
        XCTAssertEqual(announced, name)
    }

    func testLocalHostTargetIsTheOneBonjourUses() async throws {
        let publisher = DNSSDPublisher()
        publisher.fallbackHostName = { "Wrong.example." }
        let name = randomName()
        let (_, hostTarget) = try await publish(name, 40001, .local, by: publisher).announced()
        let resolved = await DNSSDTestBrowser.resolve(instance: name)
        XCTAssertEqual(hostTarget + ".", resolved?.hostTarget.lowercased())
    }

    func testLocalHostTargetFallsBackWhenNothingAnswers() async throws {
        let publisher = DNSSDPublisher()
        publisher.fallbackHostName = { "Fallback.example." }
        publisher.resolveTimeout = 0
        let (_, hostTarget) = try await publish(randomName(), 40001, .local, by: publisher).announced()
        XCTAssertEqual(hostTarget, "fallback.example")
    }

    #if os(macOS)
    func testRealProxyIsSeenOnOneInterfaceOnly() async throws {
        let (gateway, interface) = try defaultRoute()
        let index = if_nametoindex(interface)
        try XCTSkipUnless(InterfaceRoute.lookup(address: gateway) == .interface(index),
                          "the default route does not go through an ordinary network")
        let name = randomName()
        _ = try await publish(name, 40001, try classifyHost(gateway)).announced()

        let listings = await DNSSDTestBrowser.listings(for: 3).filter { $0.name == name }
        XCTAssertEqual(listings, [.init(name: name, interface: index)])
    }

    /// Our own old registration must not count as a name collision.
    func testMoveKeepsNameAndLeavesNothingBehind() async throws {
        let (_, interface) = try defaultRoute()
        let route = RouteBox(.interface(if_nametoindex(interface)))
        let publisher = DNSSDPublisher(lookup: { _ in route.value })
        let name = randomName()
        let proxy = "tci-192-0-2-10.local"
        let publication = publish(name, 40001, try classifyHost("192.0.2.10"), by: publisher)
        _ = try await publication.announced()
        var listings = await DNSSDTestBrowser.listings(for: 2).filter { $0.name.hasPrefix(name) }
        XCTAssertEqual(listings, [.init(name: name, interface: if_nametoindex(interface))])

        for next in [InterfaceRoute.Result.any, .own] {
            publication.states = []
            route.value = next
            publisher.recheckInterfaces()
            for _ in 0..<100 where publication.states.isEmpty {
                try await Task.sleep(nanoseconds: 20_000_000)
            }
            let (announced, hostTarget) = try await publication.announced()
            XCTAssertEqual(announced, name)
            // Long enough for a late rename to show.
            try await Task.sleep(nanoseconds: 4_000_000_000)
            XCTAssertEqual(publication.states, [.starting, .announced(name: name, hostTarget: hostTarget)])
            listings = await DNSSDTestBrowser.listings(for: 2).filter { $0.name.hasPrefix(name) }
            XCTAssertEqual(Set(listings.map(\.name)), [name])
            let resolved = await DNSSDTestBrowser.resolve(instance: name)
            XCTAssertEqual(resolved?.hostTarget.lowercased(), hostTarget + ".")
            XCTAssertEqual(hostTarget == proxy, next == .any)
        }
        let address = await DNSSDTestBrowser.address(of: proxy)
        XCTAssertNil(address)
    }

    /// Reads the routing table; nothing is sent.
    private func defaultRoute() throws -> (gateway: String, interface: String) {
        let route = Process()
        route.executableURL = URL(fileURLWithPath: "/sbin/route")
        route.arguments = ["-n", "get", "default"]
        let output = Pipe()
        route.standardOutput = output
        route.standardError = FileHandle.nullDevice
        try route.run()
        let text = String(decoding: output.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        route.waitUntilExit()
        func value(_ key: String) -> String? {
            text.split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }
                .first { $0.hasPrefix(key + ": ") }.map { String($0.dropFirst(key.count + 2)) }
        }
        guard let gateway = value("gateway"), let interface = value("interface"), IPAddress(gateway) != nil else {
            throw XCTSkip("this machine has no default route")
        }
        return (gateway, interface)
    }
    #endif

    private func quickPublisher() -> DNSSDPublisher {
        let publisher = DNSSDPublisher()
        publisher.retryInterval = 0.3
        return publisher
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

    var hasFailed: Bool {
        states.contains { if case .failed = $0 { return true } else { return false } }
    }

    func breakService() {
        token.map(publisher.breakService)
    }

    func simulateAnswer(error: DNSServiceErrorType, name: String) {
        token.map { publisher.simulateAnswer($0, error: error, name: name) }
    }

    /// Waits up to 8 s for a failure and then `.announced` among `states`.
    func failedThenAnnounced() async throws {
        for _ in 0..<160 {
            if hasFailed, case .announced = states.last { return }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        throw PublishFailed(message: "no failure followed by an announcement within 8 s: \(states)")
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

/// A route the test changes while the publisher reads it.
private final class RouteBox: @unchecked Sendable {
    private let lock = NSLock()
    private var route: InterfaceRoute.Result

    init(_ route: InterfaceRoute.Result) { self.route = route }

    var value: InterfaceRoute.Result {
        get { lock.withLock { route } }
        set { lock.withLock { route = newValue } }
    }
}

private struct PublishFailed: Error {
    let message: String
}
