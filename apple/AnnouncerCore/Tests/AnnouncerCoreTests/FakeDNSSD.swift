import Foundation
import dnssd
@testable import AnnouncerCore

/// Stands in for the daemon: accepts everything, unless told otherwise, and
/// says so on the queue it was given.
final class FakeDNSSD: @unchecked Sendable {
    struct Service: Equatable {
        let name: String
        let interface: UInt32
        /// The SRV target asked for; nil for this machine's own.
        let host: String?
    }
    struct Record: Equatable {
        let name: String
        let interface: UInt32
    }

    private let lock = NSRecursiveLock()
    private var lastRef = 0
    /// What to call back once the ref has a queue.
    private var pending: [OpaquePointer: () -> Void] = [:]
    private var queues: [OpaquePointer: DispatchQueue] = [:]
    private var alive: Set<OpaquePointer> = []
    private var liveServices: [OpaquePointer: Service] = [:]
    private var liveRecords: [OpaquePointer: LinkedRecord] = [:]
    private var deadConnections: Set<OpaquePointer> = []
    private var _callbacksToReleased = 0
    private var _recordErrors: [String: DNSServiceErrorType] = [:]
    private var _serviceErrors: [UInt32: DNSServiceErrorType] = [:]

    /// A record the library holds, with what it calls when the connection is lost.
    private struct LinkedRecord {
        let connection: OpaquePointer
        let record: Record
        /// The publisher's object behind the C context. Weak: C does not keep it alive.
        weak var context: AnyObject?
        let connectionLost: () -> Void
    }
    private var log: [String] = []

    var services: [Service] { lock.withLock { Array(liveServices.values) } }
    var records: [Record] { lock.withLock { liveRecords.values.map(\.record) } }
    /// Every registration and removal, in order.
    var history: [String] { lock.withLock { log } }

    /// How often a callback was due whose context was released already. The
    /// real library would have used the freed object; the call is left out here.
    var callbacksToReleased: Int { lock.withLock { _callbacksToReleased } }

    /// What the daemon answers for a record of this name; none means accepted.
    var recordErrors: [String: DNSServiceErrorType] {
        get { lock.withLock { _recordErrors } }
        set { lock.withLock { _recordErrors = newValue } }
    }
    /// The same for a service on this interface.
    var serviceErrors: [UInt32: DNSServiceErrorType] {
        get { lock.withLock { _serviceErrors } }
        set { lock.withLock { _serviceErrors = newValue } }
    }

    /// Cuts the connections there are. As with the real library, the next use
    /// of one fails, and then its records are told.
    func killConnections() {
        lock.withLock { deadConnections.formUnion(liveRecords.values.map(\.connection)) }
    }

    private func noticeLoss(of connection: OpaquePointer) -> DNSServiceErrorType {
        queues[connection]!.async { [self] in
            let linked = lock.withLock {
                alive.contains(connection) ? liveRecords.values.filter { $0.connection == connection } : []
            }
            for entry in linked {
                if entry.context == nil {
                    lock.withLock { _callbacksToReleased += 1 }
                } else {
                    entry.connectionLost()
                }
            }
        }
        return DNSServiceErrorType(kDNSServiceErr_ServiceNotRunning)
    }

    var calls: DNSSDCalls {
        var calls = DNSSDCalls()
        calls.socket = { _ in -1 }
        calls.setQueue = { [self] ref, queue in
            lock.withLock {
                queues[ref!] = queue
                if let callback = pending.removeValue(forKey: ref!) { answer(on: ref!, callback) }
            }
            return 0
        }
        calls.deallocate = { [self] ref in
            lock.withLock {
                alive.remove(ref!)
                if let service = liveServices.removeValue(forKey: ref!) {
                    log.append("- \(service.name) \(service.interface)")
                }
                for (key, value) in liveRecords where value.connection == ref! { removeRecord(key, value.record) }
            }
        }
        calls.register = { [self] ref, _, interface, name, _, _, host, _, _, _, callback, context in
            lock.withLock {
                let new = makeRef()
                ref!.pointee = new
                let service = Service(name: String(cString: name!), interface: interface,
                                      host: host.map { String(cString: $0) })
                liveServices[new] = service
                log.append("+ \(service.name) \(interface)")
                let error = _serviceErrors[interface] ?? 0
                pending[new] = {
                    callback!(new, DNSServiceFlags(kDNSServiceFlagsAdd), error, service.name, "_tci._tcp", "local.", context)
                }
            }
            return 0
        }
        calls.resolve = { [self] ref, _, _, _, _, _, callback, context in
            lock.withLock {
                let new = makeRef()
                ref!.pointee = new
                pending[new] = { callback!(new, 0, 0, 0, "", "This-Mac.local.", 0, 0, nil, context) }
            }
            return 0
        }
        calls.createConnection = { [self] ref in
            lock.withLock { ref!.pointee = makeRef() }
            return 0
        }
        calls.registerRecord = { [self] connection, ref, _, interface, name, _, _, _, _, _, callback, context in
            lock.withLock {
                if deadConnections.contains(connection!) { return noticeLoss(of: connection!) }
                let new = makeRef()
                ref!.pointee = new
                let record = Record(name: String(cString: name!), interface: interface)
                liveRecords[new] = LinkedRecord(
                    connection: connection!, record: record,
                    context: Unmanaged<AnyObject>.fromOpaque(context!).takeUnretainedValue(),
                    connectionLost: {
                        callback!(connection, nil, 0, DNSServiceErrorType(kDNSServiceErr_ServiceNotRunning), context)
                    })
                log.append("+ \(record.name) \(interface)")
                let error = _recordErrors[record.name] ?? 0
                answer(on: connection!) { callback!(connection, new, 0, error, context) }
                return 0
            }
        }
        calls.removeRecord = { [self] connection, ref, _ in
            lock.withLock {
                // The record stays linked.
                if deadConnections.contains(connection!) { return noticeLoss(of: connection!) }
                if let entry = liveRecords[ref!] { removeRecord(ref!, entry.record) }
                return 0
            }
        }
        return calls
    }

    private func makeRef() -> OpaquePointer {
        lastRef += 16
        let ref = OpaquePointer(bitPattern: lastRef)!
        alive.insert(ref)
        return ref
    }

    private func removeRecord(_ ref: OpaquePointer, _ record: Record) {
        liveRecords[ref] = nil
        log.append("- \(record.name) \(record.interface)")
    }

    private func answer(on ref: OpaquePointer, _ callback: @escaping () -> Void) {
        queues[ref]!.async { [self] in
            // Deallocated on this same queue, so it cannot go in between.
            if lock.withLock({ alive.contains(ref) }) { callback() }
        }
    }
}
