import Foundation
import Network

/// A TCI server found on this machine.
public struct FoundServer: Equatable, Sendable {
    public var port: Int
    public var info: TCIInfo
    /// It does not answer on the address the network would reach it by.
    public var loopbackOnly: Bool
}

public let candidatePorts = [40001, 50001, 40002, 50002]

/// Looks for TCI servers on this machine, in the order of `candidatePorts`.
public func detectLocalTCI() async -> [FoundServer] {
    await detectLocalTCI(ports: candidatePorts, lanAddress: firstNonLoopbackIPv4())
}

/// `lanAddress` nil means the machine has no address but loopback.
func detectLocalTCI(ports: [Int], lanAddress: String?) async -> [FoundServer] {
    await withTaskGroup(of: (Int, FoundServer?).self) { group in
        for (index, port) in ports.enumerated() {
            group.addTask {
                guard let info = try? await probeTCI(host: "127.0.0.1", port: port, timeout: 1.5) else {
                    return (index, nil)
                }
                var loopbackOnly = false
                if let lanAddress {
                    loopbackOnly = !(await acceptsTCP(host: lanAddress, port: port, timeout: 0.5))
                }
                return (index, FoundServer(port: port, info: info, loopbackOnly: loopbackOnly))
            }
        }
        var found: [(Int, FoundServer)] = []
        for await (index, server) in group {
            if let server {
                found.append((index, server))
            }
        }
        return found.sorted { $0.0 < $1.0 }.map(\.1)
    }
}

/// A plain TCP connect: nothing is sent.
private func acceptsTCP(host: String, port: Int, timeout: TimeInterval) async -> Bool {
    guard let port = UInt16(exactly: port).flatMap(NWEndpoint.Port.init(rawValue:)) else { return false }
    let connection = NWConnection(host: NWEndpoint.Host(host), port: port, using: .tcp)
    let queue = DispatchQueue(label: "AnnouncerCore.connect")
    return await withCheckedContinuation { continuation in
        // Called on `queue` only; the first answer counts.
        let finish: @Sendable (Bool) -> Void = { accepted in
            guard connection.stateUpdateHandler != nil else { return }
            connection.stateUpdateHandler = nil
            connection.cancel()
            continuation.resume(returning: accepted)
        }
        connection.stateUpdateHandler = { state in
            switch state {
            case .ready: finish(true)
            case .waiting, .failed: finish(false)
            default: break
            }
        }
        queue.asyncAfter(deadline: .now() + timeout) { finish(false) }
        connection.start(queue: queue)
    }
}

/// The first IPv4 address of an interface that is up and is not loopback.
private func firstNonLoopbackIPv4() -> String? {
    var list: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&list) == 0 else { return nil }
    defer { freeifaddrs(list) }
    for entry in sequence(first: list, next: { $0?.pointee.ifa_next }) {
        guard let interface = entry?.pointee,
              interface.ifa_flags & UInt32(IFF_UP) != 0,
              interface.ifa_flags & UInt32(IFF_LOOPBACK) == 0,
              let address = interface.ifa_addr,
              address.pointee.sa_family == UInt8(AF_INET)
        else { continue }
        var host = [CChar](repeating: 0, count: Int(NI_MAXHOST))
        if getnameinfo(address, socklen_t(address.pointee.sa_len), &host, socklen_t(host.count),
                       nil, 0, NI_NUMERICHOST) == 0 {
            return String(cString: host)
        }
    }
    return nil
}
