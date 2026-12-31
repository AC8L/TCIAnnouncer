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

    func testNotAnAddressIsAny() {
        XCTAssertEqual(InterfaceRoute.lookup(address: "not an address"), .any)
    }

    func testUnroutableIsAny() throws {
        // A documentation address: nobody has it, but a default route leads there all the same.
        let address = "2001:db8::1"
        try XCTSkipIf(hasRoute(toIPv6: address), "this machine has a route for \(address)")
        XCTAssertEqual(InterfaceRoute.lookup(address: address), .any)
    }

    /// Asks the system without the code under test. Connecting a UDP socket sends nothing.
    private func hasRoute(toIPv6 text: String) -> Bool {
        var address = sockaddr_in6()
        address.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
        address.sin6_family = sa_family_t(AF_INET6)
        address.sin6_port = UInt16(9).bigEndian
        guard inet_pton(AF_INET6, text, &address.sin6_addr) == 1 else { return false }
        let descriptor = socket(AF_INET6, SOCK_DGRAM, 0)
        guard descriptor >= 0 else { return false }
        defer { close(descriptor) }
        return withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(descriptor, $0, socklen_t(MemoryLayout<sockaddr_in6>.size)) == 0
            }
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
