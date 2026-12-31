import Foundation
import dnssd

/// One service to announce.
public struct ServiceSpec: Equatable, Sendable {
    public var instance: String
    public var port: Int
    public var target: AnnounceTarget

    public init(instance: String, port: Int, target: AnnounceTarget) {
        self.instance = instance
        self.port = port
        self.target = target
    }
}

public enum PublishState: Equatable, Sendable {
    case starting
    /// `name` is the one really used: Bonjour renames when it is taken.
    /// `hostTarget` has no trailing dot.
    case announced(name: String, hostTarget: String)
    /// A sentence for the user.
    case failed(String)
}

public protocol ServicePublishing: AnyObject {
    /// `onState` is called on the main queue, never from inside `publish`.
    func publish(_ spec: ServiceSpec, onState: @escaping (PublishState) -> Void) -> UUID
    /// Called on the main queue, it guarantees that no state is reported afterwards.
    func cancel(_ token: UUID)
    /// Drops every registration with the daemon and makes each again (iOS: after the app was suspended).
    func restartAll()
}

/// Publishes through the system's Bonjour (the `dns_sd` API).
public final class DNSSDPublisher: ServicePublishing, @unchecked Sendable {
    /// Every `dns_sd` call and callback, and all state but `live`, is on this queue.
    private let queue = DispatchQueue(label: "AnnouncerCore.dnssd")
    private var registrations: [UUID: Registration] = [:]
    /// The proxy address records, all on `connection`.
    private var records: [IPAddress: AddressRecord] = [:]
    private var connection: DNSServiceRef?
    /// Kept for `breakSharedConnection` only.
    private var connectionSocket: Int32 = -1
    /// Runs while an announcement is down because the daemon dropped it.
    private var retryTimer: DispatchSourceTimer?

    /// How often announcements the daemon dropped are tried again. This and the
    /// next two are changed by tests only, before the first `publish`.
    var retryInterval: TimeInterval = 10
    /// How long to wait for the host name the daemon really gave a local service.
    var resolveTimeout: TimeInterval = 2
    var fallbackHostName: () -> String = { ProcessInfo.processInfo.hostName }

    /// The tokens not cancelled yet: a state already on its way to the main
    /// queue is dropped when its token is gone.
    private var live: Set<UUID> = []
    private let liveLock = NSLock()

    public init() {}

    deinit {
        retryTimer?.cancel()
        let registrations = Array(registrations.values)
        let records = Array(records.values)
        let connection = connection
        queue.async {
            registrations.forEach { $0.deallocate() }
            if let connection { DNSServiceRefDeallocate(connection) }
            // C holds pointers to the records until here.
            withExtendedLifetime(records) {}
        }
    }

    public func publish(_ spec: ServiceSpec, onState: @escaping (PublishState) -> Void) -> UUID {
        let registration = Registration(spec: spec, onState: onState, publisher: self)
        _ = liveLock.withLock { live.insert(registration.token) }
        queue.async {
            self.registrations[registration.token] = registration
            self.start(registration)
        }
        return registration.token
    }

    public func cancel(_ token: UUID) {
        _ = liveLock.withLock { live.remove(token) }
        queue.async {
            guard let registration = self.registrations.removeValue(forKey: token) else { return }
            registration.deallocate()
            if case .ip(let address) = registration.spec.target {
                self.releaseRecord(for: address, user: token)
            }
            self.updateRetryTimer()
        }
    }

    public func restartAll() {
        queue.async {
            // Its records go with the connection.
            if let connection = self.connection { DNSServiceRefDeallocate(connection) }
            self.connection = nil
            self.records = [:]
            self.registrations.values.forEach(self.start)
        }
    }

    // MARK: The service record

    private func start(_ registration: Registration) {
        registration.deallocate()
        registration.name = nil
        registration.host = nil
        registration.failure = nil

        let spec = registration.spec
        let host: String?
        switch spec.target {
        case .local:
            host = nil
        case .ip(let address):
            host = address.proxyLabel + ".local."
            holdRecord(for: address, user: registration.token)
        case .hostname(let name):
            host = name + "."
        }

        var ref: DNSServiceRef?
        var error = DNSServiceRegister(
            &ref, 0, 0, spec.instance, "_tci._tcp", "local.", host, UInt16(spec.port).bigEndian, 0, nil,
            { _, flags, error, name, _, _, context in
                guard let context else { return }
                let registration = Unmanaged<Registration>.fromOpaque(context).takeUnretainedValue()
                registration.publisher?.serviceAnswered(registration, flags: flags, error: error,
                                                        name: name.map { String(cString: $0) } ?? "")
            },
            Unmanaged.passUnretained(registration).toOpaque())
        if error == kDNSServiceErr_NoError {
            registration.ref = ref
            registration.socket = DNSServiceRefSockFD(ref)
            error = DNSServiceSetDispatchQueue(ref, queue)
        }
        if error != kDNSServiceErr_NoError {
            registration.failure = Failure(error)
        }
        update(registration)
    }

    private func serviceAnswered(_ registration: Registration, flags: DNSServiceFlags,
                                 error: DNSServiceErrorType, name: String) {
        if error != kDNSServiceErr_NoError {
            registration.failure = Failure(error)
        } else {
            registration.failure = nil
            // Without the flag the name was withdrawn, and another may follow.
            let announced = flags & DNSServiceFlags(kDNSServiceFlagsAdd) != 0 ? name : nil
            if announced != registration.name {
                registration.name = announced
                registration.host = nil
                registration.stopResolving()
                if let announced { findHost(of: registration, name: announced) }
            }
        }
        update(registration)
    }

    /// Sets `host`. For a local service only the daemon knows it: the name this
    /// device has elsewhere can be a different one.
    private func findHost(of registration: Registration, name: String) {
        switch registration.spec.target {
        case .ip(let address):
            registration.host = address.proxyLabel + ".local"
            return
        case .hostname(let host):
            registration.host = host
            return
        case .local:
            break
        }
        let error = DNSServiceResolve(
            &registration.resolveRef, 0, 0, name, "_tci._tcp", "local.",
            { _, _, _, error, _, host, _, _, _, context in
                guard let context else { return }
                let registration = Unmanaged<Registration>.fromOpaque(context).takeUnretainedValue()
                let host = error == kDNSServiceErr_NoError ? host.map { String(cString: $0) } : nil
                registration.publisher?.hostFound(host, for: registration)
            },
            Unmanaged.passUnretained(registration).toOpaque())
        guard error == kDNSServiceErr_NoError,
              DNSServiceSetDispatchQueue(registration.resolveRef, queue) == kDNSServiceErr_NoError
        else { return hostFound(nil, for: registration) }

        registration.resolveCount += 1
        let count = registration.resolveCount
        queue.asyncAfter(deadline: .now() + resolveTimeout) { [weak self, weak registration] in
            guard let registration, registration.resolveCount == count, registration.resolveRef != nil else { return }
            self?.hostFound(nil, for: registration)
        }
    }

    /// `host` nil: the daemon did not say.
    private func hostFound(_ host: String?, for registration: Registration) {
        registration.stopResolving()
        let name = (host ?? fallbackHostName()).lowercased()
        registration.host = name.hasSuffix(".") ? String(name.dropLast()) : name
        update(registration)
    }

    /// Reports what the service and its address record amount to together.
    private func update(_ registration: Registration) {
        let record = record(of: registration)
        if let failure = registration.failure ?? record?.failure {
            report(.failed(failure.message), for: registration)
        } else if let name = registration.name, let host = registration.host, record?.isRegistered ?? true {
            report(.announced(name: name, hostTarget: host), for: registration)
        } else {
            report(.starting, for: registration)
        }
        updateRetryTimer()
    }

    private func record(of registration: Registration) -> AddressRecord? {
        guard case .ip(let address) = registration.spec.target else { return nil }
        return records[address]
    }

    private func report(_ state: PublishState, for registration: Registration) {
        guard state != registration.reported else { return }
        registration.reported = state
        DispatchQueue.main.async { [weak self] in
            guard let self, self.liveLock.withLock({ self.live.contains(registration.token) }) else { return }
            registration.onState(state)
        }
    }

    // MARK: Coming back after the daemon dropped us

    private var dropped: [Registration] {
        registrations.values.filter {
            $0.failure?.isDaemonGone == true || record(of: $0)?.failure?.isDaemonGone == true
        }
    }

    private func updateRetryTimer() {
        if dropped.isEmpty {
            retryTimer?.cancel()
            retryTimer = nil
        } else if retryTimer == nil {
            let timer = DispatchSource.makeTimerSource(queue: queue)
            timer.schedule(deadline: .now() + retryInterval, repeating: retryInterval)
            timer.setEventHandler { [weak self] in
                guard let self else { return }
                self.dropped.forEach(self.start)
            }
            timer.resume()
            retryTimer = timer
        }
    }

    // MARK: The proxy address records

    /// One record serves every announcement of the same address.
    private func holdRecord(for address: IPAddress, user: UUID) {
        let record = records[address] ?? AddressRecord(address: address, publisher: self)
        records[address] = record
        record.users.insert(user)
        guard record.ref == nil else { return }
        // New, or failed before: a new user is a reason to try again.
        record.failure = nil
        var error = register(record)
        if isDaemonGone(error) {
            // The connection may have died unnoticed: once more, on a new one.
            abandonConnection(error, sparing: record)
            error = register(record)
        }
        if isDaemonGone(error) {
            abandonConnection(error)
        }
        if error != kDNSServiceErr_NoError {
            fail(record, error)
        }
    }

    private func register(_ record: AddressRecord) -> DNSServiceErrorType {
        if connection == nil {
            var ref: DNSServiceRef?
            var error = DNSServiceCreateConnection(&ref)
            guard error == kDNSServiceErr_NoError else { return error }
            // Not available any more once the queue is set.
            connectionSocket = DNSServiceRefSockFD(ref)
            error = DNSServiceSetDispatchQueue(ref, queue)
            guard error == kDNSServiceErr_NoError else {
                DNSServiceRefDeallocate(ref)
                return error
            }
            connection = ref
        }
        let address = record.address
        let error = DNSServiceRegisterRecord(
            connection, &record.ref, DNSServiceFlags(kDNSServiceFlagsUnique), 0, address.proxyLabel + ".local",
            UInt16(address.isIPv6 ? kDNSServiceType_AAAA : kDNSServiceType_A), UInt16(kDNSServiceClass_IN),
            UInt16(address.bytes.count), address.bytes, 120,
            { connection, ref, _, error, context in
                guard let context else { return }
                let record = Unmanaged<AddressRecord>.fromOpaque(context).takeUnretainedValue()
                record.publisher?.recordAnswered(record, on: connection, ref: ref, error: error)
            },
            Unmanaged.passUnretained(record).toOpaque())
        if error != kDNSServiceErr_NoError { record.ref = nil }
        return error
    }

    private func recordAnswered(_ record: AddressRecord, on source: DNSServiceRef?, ref: DNSRecordRef?,
                                error: DNSServiceErrorType) {
        // Otherwise it comes from a connection already given up on.
        guard let connection, source == connection else { return }
        // Before looking at `ref`, which is nil when the whole connection is lost.
        if isDaemonGone(error) { return abandonConnection(error) }
        guard let current = record.ref, current == ref else { return }
        if error == kDNSServiceErr_NoError {
            record.isRegistered = true
            updateUsers(of: record)
        } else {
            DNSServiceRemoveRecord(connection, ref, 0)
            fail(record, error)
        }
    }

    private func releaseRecord(for address: IPAddress, user: UUID) {
        guard let record = records[address] else { return }
        record.users.remove(user)
        guard record.users.isEmpty else { return }
        records[address] = nil
        guard let connection else { return }
        if records.isEmpty {
            // Takes the record along. An idle connection could die unnoticed.
            DNSServiceRefDeallocate(connection)
            self.connection = nil
        } else if let ref = record.ref {
            DNSServiceRemoveRecord(connection, ref, 0)
        }
    }

    private func fail(_ record: AddressRecord, _ error: DNSServiceErrorType) {
        record.ref = nil
        record.isRegistered = false
        record.failure = Failure(error)
        if error == kDNSServiceErr_NameConflict {
            record.failure?.message = "Another device on the network already uses the name \(record.address.proxyLabel).local for a different address. Turn off the other announcer, then turn this announcement off and on."
        }
        updateUsers(of: record)
    }

    /// The daemon dropped us, and with us every record on the connection. The
    /// next record gets a new connection. `spared` is not reported as failed.
    private func abandonConnection(_ error: DNSServiceErrorType, sparing spared: AddressRecord? = nil) {
        guard let connection else { return }
        self.connection = nil
        let lost = Array(records.values)
        lost.filter { $0 !== spared }.forEach { fail($0, error) }
        // Later, because this may run inside one of its callbacks.
        queue.async {
            DNSServiceRefDeallocate(connection)
            withExtendedLifetime(lost) {}
        }
    }

    private func updateUsers(of record: AddressRecord) {
        record.users.compactMap { registrations[$0] }.forEach(update)
    }

    // MARK: For tests

    /// Cuts the shared connection to the daemon, as a daemon that stops does.
    func breakSharedConnection() {
        queue.async {
            if self.connection != nil { shutdown(self.connectionSocket, SHUT_RDWR) }
        }
    }

    /// Cuts the connection of one service to the daemon.
    func breakService(_ token: UUID) {
        queue.async {
            guard let registration = self.registrations[token], registration.ref != nil else { return }
            shutdown(registration.socket, SHUT_RDWR)
        }
    }

    /// Acts as if the daemon had answered this for the service.
    func simulateAnswer(_ token: UUID, error: DNSServiceErrorType, name: String) {
        queue.async {
            guard let registration = self.registrations[token] else { return }
            self.serviceAnswered(registration, flags: DNSServiceFlags(kDNSServiceFlagsAdd), error: error, name: name)
        }
    }
}

/// One `publish`. C holds a pointer to it until `deallocate`.
private final class Registration {
    let token = UUID()
    let spec: ServiceSpec
    let onState: (PublishState) -> Void
    weak var publisher: DNSSDPublisher?
    var ref: DNSServiceRef?
    /// Kept for `breakService` only.
    var socket: Int32 = -1
    var name: String?
    /// What clients get as the host, without the trailing dot.
    var host: String?
    var resolveRef: DNSServiceRef?
    /// Tells the time limit of one resolve from that of the next.
    var resolveCount = 0
    var failure: Failure?
    var reported: PublishState?

    init(spec: ServiceSpec, onState: @escaping (PublishState) -> Void, publisher: DNSSDPublisher) {
        self.spec = spec
        self.onState = onState
        self.publisher = publisher
    }

    func deallocate() {
        if let ref { DNSServiceRefDeallocate(ref) }
        ref = nil
        stopResolving()
    }

    func stopResolving() {
        if let resolveRef { DNSServiceRefDeallocate(resolveRef) }
        resolveRef = nil
    }
}

/// The A or AAAA record of one address, shared by its users.
private final class AddressRecord {
    let address: IPAddress
    weak var publisher: DNSSDPublisher?
    var users: Set<UUID> = []
    var ref: DNSRecordRef?
    var isRegistered = false
    var failure: Failure?

    init(address: IPAddress, publisher: DNSSDPublisher) {
        self.address = address
        self.publisher = publisher
    }
}

private struct Failure {
    var message: String
    let isDaemonGone: Bool

    init(_ error: DNSServiceErrorType) {
        message = describe(error)
        isDaemonGone = AnnouncerCore.isDaemonGone(error)
    }
}

private func isDaemonGone(_ error: DNSServiceErrorType) -> Bool {
    error == kDNSServiceErr_DefunctConnection || error == kDNSServiceErr_ServiceNotRunning
}

private func describe(_ error: DNSServiceErrorType) -> String {
    switch Int(error) {
    case kDNSServiceErr_DefunctConnection, kDNSServiceErr_ServiceNotRunning:
        return "The system's Bonjour service is not answering. This announcement comes back by itself as soon as it does."
    case kDNSServiceErr_PolicyDenied, kDNSServiceErr_NoAuth:
        return "This app is not allowed to use the local network. Allow it in the system settings under Privacy, Local Network, then turn this announcement off and on."
    case kDNSServiceErr_NameConflict:
        return "Another service on the network already uses this name. Choose a different name."
    default:
        return "The system's Bonjour service refused this announcement (error \(error)). Turn it off and on to try again."
    }
}
