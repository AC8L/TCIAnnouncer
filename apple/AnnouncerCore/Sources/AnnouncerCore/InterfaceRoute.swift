import Foundation

/// Finds the network interface the system reaches an address through (spec §3, "Interfaces").
struct InterfaceRoute {
    enum Result: Equatable {
        /// The address is one of this device's own.
        case own
        /// An interface index.
        case interface(UInt32)
        /// No single interface to announce on: use all.
        case any
    }

    /// `address` is an IP address, with a zone where a link-local one needs it.
    /// Sends nothing: connecting a UDP socket only makes the system choose a route.
    static func lookup(address: String) -> Result {
        guard let target = SocketAddress(numeric: address) else { return .any }
        if target.isLoopback { return .own }
        // Without its zone it does not say which interface it is on.
        if target.isLinkLocal, target.scope == 0 { return .any }
        let own = ownAddresses()
        if own.contains(where: { $0.owns(target) }) { return .own }

        guard let source = sourceAddress(for: target),
              let interface = own.first(where: { $0.address.bytes == source.bytes && $0.isLAN
                  && (source.scope == 0 || source.scope == $0.index) })
        else { return .any }
        return .interface(interface.index)
    }

    /// The first address of a host name, with a zone where it needs one; nil
    /// when there is none within `timeout`. Blocks: not for the main thread.
    static func resolveFirstAddress(host: String, timeout: TimeInterval,
                                    resolver: @escaping (String) -> String? = firstAddress) -> String? {
        guard !host.isEmpty else { return nil }
        let answer = Answer()
        // `getaddrinfo` cannot be stopped: a late answer is dropped.
        DispatchQueue.global(qos: .utility).async {
            answer.set(resolver(host))
        }
        return answer.wait(timeout)
    }

    private static func firstAddress(_ host: String) -> String? {
        var hints = addrinfo()
        hints.ai_socktype = SOCK_DGRAM
        var list: UnsafeMutablePointer<addrinfo>?
        guard getaddrinfo(host, nil, &hints, &list) == 0, let first = list else { return nil }
        defer { freeaddrinfo(list) }
        var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
        guard getnameinfo(first.pointee.ai_addr, first.pointee.ai_addrlen, &text, socklen_t(text.count),
                          nil, 0, NI_NUMERICHOST) == 0 else { return nil }
        return String(cString: text)
    }

    /// The address the system would send from.
    private static func sourceAddress(for target: SocketAddress) -> SocketAddress? {
        let descriptor = socket(target.family, SOCK_DGRAM, 0)
        guard descriptor >= 0 else { return nil }
        defer { close(descriptor) }
        guard target.withSockaddr({ connect(descriptor, $0, $1) }) == 0 else { return nil }
        var storage = sockaddr_storage()
        var length = socklen_t(MemoryLayout<sockaddr_storage>.size)
        return withUnsafeMutablePointer(to: &storage) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                getsockname(descriptor, $0, &length) == 0 ? SocketAddress($0) : nil
            }
        }
    }

    private static func ownAddresses() -> [OwnAddress] {
        var list: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&list) == 0 else { return [] }
        defer { freeifaddrs(list) }
        return sequence(first: list, next: { $0?.pointee.ifa_next }).compactMap { entry in
            guard let entry = entry?.pointee, entry.ifa_flags & UInt32(IFF_UP) != 0,
                  let address = entry.ifa_addr.flatMap({ SocketAddress($0) }) else { return nil }
            return OwnAddress(address: address, index: if_nametoindex(entry.ifa_name), flags: Int32(bitPattern: entry.ifa_flags))
        }
    }
}

private struct OwnAddress {
    let address: SocketAddress
    let index: UInt32
    let flags: Int32

    /// An ordinary network, where mDNS works.
    var isLAN: Bool {
        flags & IFF_LOOPBACK == 0 && flags & IFF_POINTOPOINT == 0 && flags & IFF_MULTICAST != 0
    }

    func owns(_ target: SocketAddress) -> Bool {
        address.bytes == target.bytes && (!target.isLinkLocal || target.scope == index)
    }
}

/// An IPv4 or IPv6 socket address without its port.
private struct SocketAddress {
    /// 4 or 16 bytes.
    let bytes: [UInt8]
    /// The interface index of a link-local IPv6 address, 0 when not given.
    let scope: UInt32

    var family: Int32 { bytes.count == 4 ? AF_INET : AF_INET6 }
    var isLinkLocal: Bool { bytes.count == 16 && bytes[0] == 0xfe && bytes[1] & 0xc0 == 0x80 }
    var isLoopback: Bool {
        bytes.count == 4 ? bytes[0] == 127 : bytes.dropLast().allSatisfy { $0 == 0 } && bytes.last == 1
    }

    init?(_ address: UnsafePointer<sockaddr>) {
        switch Int32(address.pointee.sa_family) {
        case AF_INET:
            bytes = address.withMemoryRebound(to: sockaddr_in.self, capacity: 1) {
                withUnsafeBytes(of: $0.pointee.sin_addr) { Array($0) }
            }
            scope = 0
        case AF_INET6:
            let (raw, zone) = address.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) {
                (withUnsafeBytes(of: $0.pointee.sin6_addr) { Array($0) }, $0.pointee.sin6_scope_id)
            }
            bytes = raw
            scope = zone
        default:
            return nil
        }
    }

    init?(numeric text: String) {
        var hints = addrinfo()
        hints.ai_flags = AI_NUMERICHOST
        hints.ai_socktype = SOCK_DGRAM
        var list: UnsafeMutablePointer<addrinfo>?
        guard getaddrinfo(text, nil, &hints, &list) == 0, let first = list?.pointee.ai_addr else { return nil }
        defer { freeaddrinfo(list) }
        self.init(first)
    }

    func withSockaddr<T>(_ body: (UnsafePointer<sockaddr>, socklen_t) -> T) -> T {
        // Any port will do. Port 0 cannot be connected to.
        let port = UInt16(9).bigEndian
        func call<S>(_ address: S) -> T {
            withUnsafePointer(to: address) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { body($0, socklen_t(MemoryLayout<S>.size)) }
            }
        }
        if bytes.count == 4 {
            var address = sockaddr_in()
            address.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            address.sin_family = sa_family_t(AF_INET)
            address.sin_port = port
            withUnsafeMutableBytes(of: &address.sin_addr) { $0.copyBytes(from: bytes) }
            return call(address)
        }
        var address = sockaddr_in6()
        address.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
        address.sin6_family = sa_family_t(AF_INET6)
        address.sin6_port = port
        address.sin6_scope_id = scope
        withUnsafeMutableBytes(of: &address.sin6_addr) { $0.copyBytes(from: bytes) }
        return call(address)
    }
}

/// A value one thread waits for and another sets.
private final class Answer: @unchecked Sendable {
    private let lock = NSLock()
    private let done = DispatchSemaphore(value: 0)
    private var value: String?

    func set(_ value: String?) {
        lock.withLock { self.value = value }
        done.signal()
    }

    func wait(_ timeout: TimeInterval) -> String? {
        guard done.wait(timeout: .now() + timeout) == .success else { return nil }
        return lock.withLock { value }
    }
}
