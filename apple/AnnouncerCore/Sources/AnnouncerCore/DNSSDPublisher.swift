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
    /// Moves announcements of other machines whose network interface has
    /// changed. The rest are not touched. For when the network changed.
    func recheckInterfaces()
}

/// Publishes through the system's Bonjour (the `dns_sd` API).
public final class DNSSDPublisher: ServicePublishing, @unchecked Sendable {
    /// Every `dns_sd` call and callback, and all state but `live`, is on this queue.
    private let queue = DispatchQueue(label: "AnnouncerCore.dnssd")
    private var registrations: [UUID: Registration] = [:]
    /// The proxy address records, all on `connection`.
    private var records: [RecordKey: AddressRecord] = [:]
    private var connection: DNSServiceRef?
    /// Kept for `breakSharedConnection` only.
    private var connectionSocket: Int32 = -1
    /// Runs while an announcement is down because the daemon dropped it.
    private var retryTimer: DispatchSourceTimer?
    /// Runs while an announcement of another machine is published.
    private var recheckTimer: DispatchSourceTimer?

    private let lookup: (String) -> InterfaceRoute.Result
    /// Blocks until the name is resolved or time is up.
    private let resolve: (String) -> String?
    private let dns: DNSSDCalls

    /// How often announcements the daemon dropped are tried again. This and the
    /// next three are changed by tests only, before the first `publish`.
    var retryInterval: TimeInterval = 10
    /// How often the interfaces are looked at again.
    var recheckInterval: TimeInterval = 60
    /// How long to wait for the host name the daemon really gave a local service.
    var resolveTimeout: TimeInterval = 2
    var fallbackHostName: () -> String = { ProcessInfo.processInfo.hostName }

    /// The tokens not cancelled yet: a state already on its way to the main
    /// queue is dropped when its token is gone.
    private var live: Set<UUID> = []
    private let liveLock = NSLock()

    public convenience init() {
        self.init(lookup: InterfaceRoute.lookup)
    }

    init(lookup: @escaping (String) -> InterfaceRoute.Result,
         resolve: @escaping (String) -> String? = { InterfaceRoute.resolveFirstAddress(host: $0, timeout: 3) },
         dns: DNSSDCalls = DNSSDCalls()) {
        self.lookup = lookup
        self.resolve = resolve
        self.dns = dns
    }

    deinit {
        retryTimer?.cancel()
        recheckTimer?.cancel()
        let dns = dns
        let registrations = Array(registrations.values)
        let records = Array(records.values)
        let connection = connection
        queue.async {
            registrations.forEach { $0.deallocate() }
            if let connection { dns.deallocate(connection) }
            // C holds pointers to the records until here.
            withExtendedLifetime(records) {}
        }
    }

    public func publish(_ spec: ServiceSpec, onState: @escaping (PublishState) -> Void) -> UUID {
        let registration = Registration(spec: spec, onState: onState, dns: dns, publisher: self)
        _ = liveLock.withLock { live.insert(registration.token) }
        queue.async {
            self.registrations[registration.token] = registration
            self.update(registration)
            self.findRoute(for: registration)
            self.updateRecheckTimer()
        }
        return registration.token
    }

    public func cancel(_ token: UUID) {
        _ = liveLock.withLock { live.remove(token) }
        queue.async {
            guard let registration = self.registrations.removeValue(forKey: token) else { return }
            self.withdraw(registration)
            self.updateRetryTimer()
            self.updateRecheckTimer()
        }
    }

    public func restartAll() {
        queue.async {
            let last = self.registrations.values.map { ($0, $0.route) }
            self.registrations.values.forEach(self.withdraw)
            for (registration, route) in last {
                registration.isLookupOutdated = registration.isLookingUp
                if case .hostname = registration.spec.target, let route {
                    // At once where it was: resolving the name can take seconds.
                    self.apply(route, to: registration)
                } else {
                    self.update(registration)
                }
                self.findRoute(for: registration)
            }
        }
    }

    public func recheckInterfaces() {
        queue.async { self.recheck() }
    }

    // MARK: The interface

    private func recheck() {
        registrations.values.filter { $0.spec.target != .local }.forEach(findRoute)
    }

    /// Finds the interface to announce on and, when it is a new one, (re)starts
    /// the registration there.
    private func findRoute(for registration: Registration) {
        switch registration.spec.target {
        case .local:
            apply(.own, to: registration)
        case .ip(let address):
            apply(lookup(address.text), to: registration)
        case .hostname(let host):
            findRoute(for: registration, host: host)
        }
    }

    /// Off the queue, one lookup at a time for each registration.
    private func findRoute(for registration: Registration, host: String) {
        guard !registration.isLookingUp else {
            registration.lookAgain = true
            return
        }
        registration.isLookingUp = true
        let (resolve, lookup) = (resolve, lookup)
        DispatchQueue.global(qos: .utility).async { [weak self, queue] in
            let found = resolve(host).map(lookup)
            queue.async { self?.lookupEnded(for: registration, host: host, found: found) }
        }
    }

    /// `found` nil: the name does not resolve.
    private func lookupEnded(for registration: Registration, host: String, found: InterfaceRoute.Result?) {
        let (isOutdated, again) = (registration.isLookupOutdated, registration.lookAgain)
        registration.isLookingUp = false
        registration.isLookupOutdated = false
        registration.lookAgain = false
        guard registrations[registration.token] != nil else { return }

        // The network may have changed since it began. While nothing is
        // announced yet, its answer is still better than waiting for the next.
        if !isOutdated, !again || registration.route == nil {
            if let found { registration.resolvedRoute = found }
            // A name that is gone for now (a sleeping iPad) stays where it was.
            apply(registration.resolvedRoute ?? .any, to: registration)
        }
        if again { findRoute(for: registration, host: host) }
    }

    private func apply(_ route: InterfaceRoute.Result, to registration: Registration) {
        guard route != registration.route || isRefused(registration) else { return }
        withdraw(registration)
        registration.route = route
        start(registration)
    }

    /// Failed, and not because the daemon is gone: the retry timer sees to that.
    /// Just after a network change the daemon may not know the interface yet.
    private func isRefused(_ registration: Registration) -> Bool {
        let failure = registration.failure ?? record(of: registration)?.failure
        return failure?.isDaemonGone == false
    }

    private func withdraw(_ registration: Registration) {
        registration.reset()
        registration.route = nil
        if let key = registration.recordKey {
            registration.recordKey = nil
            releaseRecord(key, user: registration.token)
        }
    }

    private func updateRecheckTimer() {
        if !registrations.values.contains(where: { $0.spec.target != .local }) {
            recheckTimer?.cancel()
            recheckTimer = nil
        } else if recheckTimer == nil {
            let timer = DispatchSource.makeTimerSource(queue: queue)
            timer.schedule(deadline: .now() + recheckInterval, repeating: recheckInterval)
            timer.setEventHandler { [weak self] in self?.recheck() }
            timer.resume()
            recheckTimer = timer
        }
    }

    // MARK: The service record

    /// Registers on the interface found, also again after a failure.
    private func start(_ registration: Registration) {
        registration.reset()
        let spec = registration.spec
        // All interfaces.
        var interface: UInt32 = 0
        if case .interface(let index) = registration.route { interface = index }
        let host: String?
        switch registration.target {
        case .local:
            host = nil
        case .ip(let address):
            host = address.proxyLabel + ".local."
            let key = RecordKey(address: address, interface: interface)
            registration.recordKey = key
            holdRecord(key, user: registration.token)
        case .hostname(let name):
            host = name + "."
        }

        var ref: DNSServiceRef?
        var error = dns.register(
            &ref, 0, interface, spec.instance, "_tci._tcp", "local.", host, UInt16(spec.port).bigEndian, 0, nil,
            { _, flags, error, name, _, _, context in
                guard let context else { return }
                let registration = Unmanaged<Registration>.fromOpaque(context).takeUnretainedValue()
                registration.publisher?.serviceAnswered(registration, flags: flags, error: error,
                                                        name: name.map { String(cString: $0) } ?? "")
            },
            Unmanaged.passUnretained(registration).toOpaque())
        if error == kDNSServiceErr_NoError {
            registration.ref = ref
            registration.socket = dns.socket(ref)
            error = dns.setQueue(ref, queue)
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
        switch registration.target {
        case .ip(let address):
            registration.host = address.proxyLabel + ".local"
            return
        case .hostname(let host):
            registration.host = host
            return
        case .local:
            break
        }
        let error = dns.resolve(
            &registration.resolveRef, 0, 0, name, "_tci._tcp", "local.",
            { _, _, _, error, _, host, _, _, _, context in
                guard let context else { return }
                let registration = Unmanaged<Registration>.fromOpaque(context).takeUnretainedValue()
                let host = error == kDNSServiceErr_NoError ? host.map { String(cString: $0) } : nil
                registration.publisher?.hostFound(host, for: registration)
            },
            Unmanaged.passUnretained(registration).toOpaque())
        guard error == kDNSServiceErr_NoError,
              dns.setQueue(registration.resolveRef, queue) == kDNSServiceErr_NoError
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
        registration.recordKey.flatMap { records[$0] }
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

    /// One record serves every announcement of the same address and interface.
    private func holdRecord(_ key: RecordKey, user: UUID) {
        let record = records[key] ?? AddressRecord(key: key, publisher: self)
        records[key] = record
        record.users.insert(user)
        guard record.ref == nil else { return }
        // New, or failed before: a new user is a reason to try again.
        record.failure = nil
        var error = register(record)
        if isDaemonGone(error) {
            // The connection may have died unnoticed: once more, on a new one.
            abandonConnection(sparing: record)
            error = register(record)
        }
        if isDaemonGone(error) {
            abandonConnection()
        }
        if error != kDNSServiceErr_NoError {
            fail(record, error)
        }
    }

    private func register(_ record: AddressRecord) -> DNSServiceErrorType {
        if connection == nil {
            var ref: DNSServiceRef?
            var error = dns.createConnection(&ref)
            guard error == kDNSServiceErr_NoError else { return error }
            // Not available any more once the queue is set.
            connectionSocket = dns.socket(ref)
            error = dns.setQueue(ref, queue)
            guard error == kDNSServiceErr_NoError else {
                dns.deallocate(ref)
                return error
            }
            connection = ref
        }
        let address = record.key.address
        let error = dns.registerRecord(
            connection, &record.ref, DNSServiceFlags(kDNSServiceFlagsUnique), record.key.interface, address.proxyLabel + ".local",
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
        if isDaemonGone(error) { return abandonConnection() }
        guard let current = record.ref, current == ref else { return }
        if error == kDNSServiceErr_NoError {
            record.isRegistered = true
            updateUsers(of: record)
        } else {
            remove(record, from: connection)
            fail(record, error)
        }
    }

    private func releaseRecord(_ key: RecordKey, user: UUID) {
        guard let record = records[key] else { return }
        record.users.remove(user)
        guard record.users.isEmpty else { return }
        if let connection {
            if records.count == 1 {
                // Takes the record along. An idle connection could die unnoticed.
                dns.deallocate(connection)
                self.connection = nil
            } else {
                remove(record, from: connection)
            }
        }
        // Not before: C may hold a pointer to it until here.
        records[key] = nil
    }

    /// `record` must still be in `records`: when it cannot be removed, the
    /// library keeps it and may call it back until the connection is freed.
    private func remove(_ record: AddressRecord, from connection: DNSServiceRef) {
        guard let ref = record.ref else { return }
        if dns.removeRecord(connection, ref, 0) != kDNSServiceErr_NoError {
            abandonConnection()
        }
    }

    private func fail(_ record: AddressRecord, _ error: DNSServiceErrorType) {
        record.ref = nil
        record.isRegistered = false
        record.failure = Failure(error)
        if error == kDNSServiceErr_NameConflict {
            record.failure?.message = "Another device on the network already uses the name \(record.key.address.proxyLabel).local for a different address. Turn off the other announcer; this announcement then comes back within a minute."
        }
        updateUsers(of: record)
    }

    /// The connection is lost, and with it every record on it: they are tried
    /// again, on a new one. `spared` is not reported as failed.
    private func abandonConnection(sparing spared: AddressRecord? = nil) {
        guard let connection else { return }
        self.connection = nil
        let lost = Array(records.values)
        lost.filter { $0 !== spared }.forEach { fail($0, DNSServiceErrorType(kDNSServiceErr_DefunctConnection)) }
        // Later, because this may run inside one of its callbacks.
        queue.async { [dns] in
            dns.deallocate(connection)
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
    private let dns: DNSSDCalls
    weak var publisher: DNSSDPublisher?
    /// Nil until it is found.
    var route: InterfaceRoute.Result?
    /// What the host name led to when it last resolved.
    var resolvedRoute: InterfaceRoute.Result?
    var isLookingUp = false
    /// Asked for while one was running.
    var lookAgain = false
    /// The running lookup began before a restart: its answer does not count.
    var isLookupOutdated = false
    /// The address record this uses.
    var recordKey: RecordKey?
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

    init(spec: ServiceSpec, onState: @escaping (PublishState) -> Void, dns: DNSSDCalls,
         publisher: DNSSDPublisher) {
        self.spec = spec
        self.onState = onState
        self.dns = dns
        self.publisher = publisher
    }

    /// What is announced: an address of this machine is announced as local.
    var target: AnnounceTarget { route == .own ? .local : spec.target }

    /// Withdraws the service and forgets what the daemon said about it.
    func reset() {
        deallocate()
        name = nil
        host = nil
        failure = nil
    }

    func deallocate() {
        if let ref { dns.deallocate(ref) }
        ref = nil
        stopResolving()
    }

    func stopResolving() {
        if let resolveRef { dns.deallocate(resolveRef) }
        resolveRef = nil
    }
}

private struct RecordKey: Hashable {
    let address: IPAddress
    /// 0: all.
    let interface: UInt32
}

/// The A or AAAA record of one address, shared by its users.
private final class AddressRecord {
    let key: RecordKey
    weak var publisher: DNSSDPublisher?
    var users: Set<UUID> = []
    var ref: DNSRecordRef?
    var isRegistered = false
    var failure: Failure?

    init(key: RecordKey, publisher: DNSSDPublisher) {
        self.key = key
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
