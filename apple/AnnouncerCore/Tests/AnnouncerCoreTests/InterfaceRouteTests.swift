import XCTest
@testable import AnnouncerCore

final class InterfaceRouteTests: XCTestCase {
    func testLoopbackIsOwn() {
        for address in ["127.0.0.1", "127.5.6.7", "::1"] {
            XCTAssertEqual(InterfaceRoute.lookup(address: address), .own, address)
        }
    }

    func testOwnAddressIsOwn() throws {
        let own = ownAddresses()
        try XCTSkipIf(own.isEmpty, "this machine has no address but loopback")
        for address in own {
            XCTAssertEqual(InterfaceRoute.lookup(address: address.text), .own, address.text)
        }
    }

    func testLinkLocalWithoutZoneIsAny() {
        XCTAssertEqual(InterfaceRoute.lookup(address: "fe80::1"), .any)
        // Not even this machine's own: only with the zone is it clear which one is meant.
        for address in ownAddresses() where address.text.hasPrefix("fe80") {
            let bare = String(address.text.prefix { $0 != "%" })
            XCTAssertEqual(InterfaceRoute.lookup(address: bare), .any, bare)
            XCTAssertEqual(InterfaceRoute.lookup(address: "\(bare)%\(address.interface)"), .own, address.text)
        }
    }

    func testNeighbourIsOnTheInterfaceOfItsNetwork() throws {
        // Another address of the same /24 or smaller network goes out where ours is.
        guard let own = ownAddresses().first(where: { $0.isLAN && !$0.text.contains(":") }),
              let dot = own.text.lastIndex(of: "."), let last = Int(own.text[own.text.index(after: dot)...])
        else { throw XCTSkip("this machine has no IPv4 network that does multicast") }
        let neighbour = own.text[...dot] + String(last ^ 1)
        let taken = ownAddresses().contains { $0.text == neighbour }
        try XCTSkipIf(taken, "the neighbour address is this machine's too")
        XCTAssertEqual(InterfaceRoute.lookup(address: String(neighbour)), .interface(if_nametoindex(own.interface)))
    }

    func testUnroutableIsAny() {
        XCTAssertEqual(InterfaceRoute.lookup(address: "not an address"), .any)
        // Only a global IPv6 address (2000::/3) comes with a route to the others.
        let hasGlobalIPv6 = ownAddresses().contains { $0.text.contains(":") && "23".contains($0.text.first!) }
        if !hasGlobalIPv6 {
            XCTAssertEqual(InterfaceRoute.lookup(address: "2001:db8::1"), .any)
        }
    }

    func testResolveFirstAddress() {
        XCTAssertEqual(InterfaceRoute.resolveFirstAddress(host: "192.0.2.10", timeout: 3), "192.0.2.10")
        let local = InterfaceRoute.resolveFirstAddress(host: "localhost", timeout: 3)
        XCTAssertTrue(["127.0.0.1", "::1"].contains(local), "\(local ?? "nil")")
        XCTAssertNil(InterfaceRoute.resolveFirstAddress(host: "", timeout: 3))
    }

    func testResolveGivesUpInTime() {
        let start = Date()
        let answer = InterfaceRoute.resolveFirstAddress(host: "radio.example.com", timeout: 0.1) { _ in
            Thread.sleep(forTimeInterval: 1)
            return "192.0.2.10"
        }
        XCTAssertNil(answer)
        XCTAssertLessThan(Date().timeIntervalSince(start), 0.8)
    }

    private struct OwnAddress {
        let text: String
        let interface: String
        let isLAN: Bool
    }

    /// The addresses of the interfaces that are up, loopback left out.
    private func ownAddresses() -> [OwnAddress] {
        var list: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&list) == 0 else { return [] }
        defer { freeifaddrs(list) }
        var result: [OwnAddress] = []
        var next = list
        while let entry = next {
            next = entry.pointee.ifa_next
            let flags = Int32(bitPattern: entry.pointee.ifa_flags)
            guard flags & IFF_UP != 0, flags & IFF_LOOPBACK == 0, let address = entry.pointee.ifa_addr,
                  [AF_INET, AF_INET6].contains(Int32(address.pointee.sa_family)) else { continue }
            var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
            guard getnameinfo(address, socklen_t(address.pointee.sa_len), &text, socklen_t(text.count),
                              nil, 0, NI_NUMERICHOST) == 0 else { continue }
            result.append(OwnAddress(text: String(cString: text), interface: String(cString: entry.pointee.ifa_name),
                                     isLAN: flags & IFF_POINTOPOINT == 0 && flags & IFF_MULTICAST != 0))
        }
        return result
    }
}
