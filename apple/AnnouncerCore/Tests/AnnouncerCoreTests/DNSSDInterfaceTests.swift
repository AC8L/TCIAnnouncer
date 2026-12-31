import XCTest
@testable import AnnouncerCore

/// Which interface an announcement is registered on. No daemon is needed.
@MainActor
final class DNSSDInterfaceTests: XCTestCase {
    private let dns = FakeDNSSD()
    private let network = FakeNetwork()
    private var states: [UUID: [PublishState]] = [:]
    private lazy var publisher = DNSSDPublisher(lookup: network.lookup, resolve: network.resolve, dns: dns.calls)

    private let record = "tci-192-0-2-10.local"

    func testIPTargetRegistersOnRoutedInterface() async throws {
        network.routes["192.0.2.10"] = .interface(7)
        let token = publish("A", "192.0.2.10")
        try await waitFor(token, .announced(name: "A", hostTarget: record))
        XCTAssertEqual(dns.services, [.init(name: "A", interface: 7, host: record + ".")])
        XCTAssertEqual(dns.records, [.init(name: record, interface: 7)])
    }

    func testIPTargetFallsBackToAllInterfaces() async throws {
        network.routes["192.0.2.10"] = .any
        let token = publish("A", "192.0.2.10")
        try await waitFor(token, .announced(name: "A", hostTarget: record))
        XCTAssertEqual(dns.services, [.init(name: "A", interface: 0, host: record + ".")])
        XCTAssertEqual(dns.records, [.init(name: record, interface: 0)])
    }

    func testOwnAddressIsRegisteredAsLocal() async throws {
        network.routes["192.0.2.10"] = .own
        let token = publish("A", "192.0.2.10")
        try await waitFor(token, .announced(name: "A", hostTarget: "this-mac.local"))
        XCTAssertEqual(dns.services, [.init(name: "A", interface: 0, host: nil)])
        XCTAssertEqual(dns.records, [])
    }

    func testHostnameUsesInterfaceOfResolvedAddress() async throws {
        network.addresses["radio.example.com"] = "192.0.2.20"
        network.routes["192.0.2.20"] = .interface(9)
        let known = publish("Known", "radio.example.com")
        try await waitFor(known, .announced(name: "Known", hostTarget: "radio.example.com"))
        XCTAssertEqual(dns.services, [.init(name: "Known", interface: 9, host: "radio.example.com.")])

        publisher.cancel(known)
        let unknown = publish("Unknown", "nobody.example.com")
        try await waitFor(unknown, .announced(name: "Unknown", hostTarget: "nobody.example.com"))
        XCTAssertEqual(dns.services, [.init(name: "Unknown", interface: 0, host: "nobody.example.com.")])
        XCTAssertEqual(dns.records, [])
    }

    func testHostnameOfThisMachineIsRegisteredAsLocal() async throws {
        network.addresses["radio.example.com"] = "192.0.2.20"
        network.routes["192.0.2.20"] = .own
        let token = publish("A", "radio.example.com")
        try await waitFor(token, .announced(name: "A", hostTarget: "this-mac.local"))
        XCTAssertEqual(dns.services, [.init(name: "A", interface: 0, host: nil)])
    }

    func testRecheckMovesToNewInterface() async throws {
        network.routes["192.0.2.10"] = .interface(7)
        network.addresses["radio.example.com"] = "192.0.2.20"
        network.routes["192.0.2.20"] = .interface(7)
        let ip = publish("A", "192.0.2.10")
        let named = publish("B", "radio.example.com")
        try await waitFor(ip, .announced(name: "A", hostTarget: record))
        try await waitFor(named, .announced(name: "B", hostTarget: "radio.example.com"))

        // The same answer.
        let before = dns.history
        states = [:]
        let lookups = network.lookups
        publisher.recheckInterfaces()
        try await wait("both looked up again") { self.network.lookups == lookups + 2 }
        try await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(dns.history, before)
        XCTAssertEqual(states, [:])

        // Another one, for the first only.
        network.routes["192.0.2.10"] = .interface(8)
        publisher.recheckInterfaces()
        try await waitFor(ip, .announced(name: "A", hostTarget: record))
        XCTAssertEqual(Array(dns.history.dropFirst(before.count)), ["- A 7", "- \(record) 7", "+ \(record) 8", "+ A 8"])
        XCTAssertNil(states[named])
    }

    func testRecheckMovesSharedRecordOnce() async throws {
        network.routes["192.0.2.10"] = .interface(7)
        let first = publish("A", "192.0.2.10")
        let second = publish("B", "192.0.2.10")
        try await waitFor(first, .announced(name: "A", hostTarget: record))
        try await waitFor(second, .announced(name: "B", hostTarget: record))

        states = [:]
        network.routes["192.0.2.10"] = .interface(8)
        publisher.recheckInterfaces()
        try await waitFor(first, .announced(name: "A", hostTarget: record))
        try await waitFor(second, .announced(name: "B", hostTarget: record))
        XCTAssertEqual(dns.records, [.init(name: record, interface: 8)])
        XCTAssertEqual(dns.history.filter { $0 == "+ \(record) 8" }.count, 1)

        publisher.cancel(first)
        try await wait("the first is gone") { self.dns.services.count == 1 }
        XCTAssertEqual(dns.records.count, 1)
        publisher.cancel(second)
        try await wait("all is gone") { self.dns.services.isEmpty && self.dns.records.isEmpty }
    }

    func testRechecksByItselfWhilePublished() async throws {
        publisher.recheckInterval = 0.1
        network.routes["192.0.2.10"] = .interface(7)
        let token = publish("A", "192.0.2.10")
        try await waitFor(token, .announced(name: "A", hostTarget: record))
        network.routes["192.0.2.10"] = .interface(8)
        try await wait("moved") { self.dns.services.map(\.interface) == [8] }

        publisher.cancel(token)
        try await wait("withdrawn") { self.dns.services.isEmpty }
        let lookups = network.lookups
        try await Task.sleep(nanoseconds: 400_000_000)
        XCTAssertEqual(network.lookups, lookups, "nothing is looked up when nothing is published")
    }

    func testCancelDuringResolveRegistersNothing() async throws {
        network.resolveDelay = 0.3
        let token = publish("A", "radio.example.com")
        try await waitFor(token, .starting)
        publisher.cancel(token)
        try await Task.sleep(nanoseconds: 600_000_000)
        XCTAssertEqual(dns.history, [])
    }

    func testRestartAllLooksUpAgain() async throws {
        network.routes["192.0.2.10"] = .interface(7)
        let token = publish("A", "192.0.2.10")
        try await waitFor(token, .announced(name: "A", hostTarget: record))
        states = [:]
        network.routes["192.0.2.10"] = .interface(8)
        publisher.restartAll()
        try await waitFor(token, .announced(name: "A", hostTarget: record))
        XCTAssertEqual(dns.services.map(\.interface), [8])
        XCTAssertEqual(dns.records.map(\.interface), [8])
    }

    func testLocalIsUntouched() async throws {
        let token = publish("A", "localhost")
        try await waitFor(token, .announced(name: "A", hostTarget: "this-mac.local"))
        publisher.recheckInterfaces()
        try await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(dns.history, ["+ A 0"])
        XCTAssertEqual(dns.services, [.init(name: "A", interface: 0, host: nil)])
        XCTAssertEqual(network.lookups, 0)
    }

    private func publish(_ name: String, _ host: String) -> UUID {
        let key = Box<UUID?>(nil)
        let token = publisher.publish(ServiceSpec(instance: name, port: 40001, target: try! classifyHost(host))) { state in
            MainActor.assumeIsolated { self.states[key.value!, default: []].append(state) }
        }
        key.value = token
        return token
    }

    private func waitFor(_ token: UUID, _ state: PublishState) async throws {
        try await wait("\(state), got \(states[token] ?? [])") { self.states[token]?.last == state }
    }

    private func wait(_ what: String, until condition: () -> Bool) async throws {
        for _ in 0..<300 {
            if condition() { return }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        throw NotInTime(what: what)
    }
}

private struct NotInTime: Error {
    let what: String
}

private final class Box<Value> {
    var value: Value
    init(_ value: Value) { self.value = value }
}

/// The answers of the system's routing and name service.
private final class FakeNetwork: @unchecked Sendable {
    private let lock = NSLock()
    private var _routes: [String: InterfaceRoute.Result] = [:]
    private var _addresses: [String: String] = [:]
    private var _lookups = 0
    private var _resolveDelay: TimeInterval = 0

    var routes: [String: InterfaceRoute.Result] {
        get { lock.withLock { _routes } }
        set { lock.withLock { _routes = newValue } }
    }
    var addresses: [String: String] {
        get { lock.withLock { _addresses } }
        set { lock.withLock { _addresses = newValue } }
    }
    var resolveDelay: TimeInterval {
        get { lock.withLock { _resolveDelay } }
        set { lock.withLock { _resolveDelay = newValue } }
    }
    var lookups: Int { lock.withLock { _lookups } }

    func lookup(_ address: String) -> InterfaceRoute.Result {
        lock.withLock {
            _lookups += 1
            return _routes[address] ?? .any
        }
    }

    func resolve(_ host: String) -> String? {
        Thread.sleep(forTimeInterval: resolveDelay)
        return addresses[host]
    }
}
