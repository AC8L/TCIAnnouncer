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

    /// The tokens not cancelled yet: a state already on its way to the main
    /// queue is dropped when its token is gone.
    private var live: Set<UUID> = []
    private let liveLock = NSLock()

    public init() {}

    deinit {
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
        }
    }

    public func restartAll() {
        queue.async {
            self.registrations.values.forEach { $0.deallocate() }
            // Its records go with the connection.
            if let connection = self.connection { DNSServiceRefDeallocate(connection) }
            self.connection = nil
            self.records = [:]
            self.registrations.values.forEach(self.start)
        }
    }

    // MARK: The service record

    private func start(_ registration: Registration) {
        registration.name = nil
        registration.error = nil
        report(.starting, for: registration)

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
            error = DNSServiceSetDispatchQueue(ref, queue)
        }
        if error != kDNSServiceErr_NoError {
            registration.error = describe(error)
        }
        update(registration)
    }

    private func serviceAnswered(_ registration: Registration, flags: DNSServiceFlags,
                                 error: DNSServiceErrorType, name: String) {
        if error != kDNSServiceErr_NoError {
            registration.error = describe(error)
            if isDaemonGone(error) { abandonConnection(error) }
        } else {
            // Without the flag the name was withdrawn, and another may follow.
            registration.name = flags & DNSServiceFlags(kDNSServiceFlagsAdd) != 0 ? name : nil
        }
        update(registration)
    }

    /// Reports what the service and its address record amount to together.
    private func update(_ registration: Registration) {
        var record: AddressRecord?
        if case .ip(let address) = registration.spec.target {
            record = records[address]
        }
        if let error = registration.error ?? record?.error {
            report(.failed(error), for: registration)
        } else if let name = registration.name, record?.isRegistered ?? true {
            report(.announced(name: name, hostTarget: hostTarget(of: registration.spec.target)), for: registration)
        } else {
            report(.starting, for: registration)
        }
    }

    private func report(_ state: PublishState, for registration: Registration) {
        guard state != registration.reported else { return }
        registration.reported = state
        DispatchQueue.main.async { [weak self] in
            guard let self, self.liveLock.withLock({ self.live.contains(registration.token) }) else { return }
            registration.onState(state)
        }
    }

    private func hostTarget(of target: AnnounceTarget) -> String {
        switch target {
        case .local:
            let name = ProcessInfo.processInfo.hostName.lowercased()
            return name.hasSuffix(".") ? String(name.dropLast()) : name
        case .ip(let address):
            return address.proxyLabel + ".local"
        case .hostname(let name):
            return name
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
        record.error = nil
        let error = register(record)
        if error != kDNSServiceErr_NoError {
            fail(record, error)
        }
    }

    private func register(_ record: AddressRecord) -> DNSServiceErrorType {
        if connection == nil {
            var ref: DNSServiceRef?
            var error = DNSServiceCreateConnection(&ref)
            guard error == kDNSServiceErr_NoError else { return error }
            error = DNSServiceSetDispatchQueue(ref, queue)
            guard error == kDNSServiceErr_NoError else {
                DNSServiceRefDeallocate(ref)
                return error
            }
            connection = ref
        }
        let address = record.address
        return DNSServiceRegisterRecord(
            connection, &record.ref, DNSServiceFlags(kDNSServiceFlagsUnique), 0, address.proxyLabel + ".local",
            UInt16(address.isIPv6 ? kDNSServiceType_AAAA : kDNSServiceType_A), UInt16(kDNSServiceClass_IN),
            UInt16(address.bytes.count), address.bytes, 120,
            { _, ref, _, error, context in
                guard let context else { return }
                let record = Unmanaged<AddressRecord>.fromOpaque(context).takeUnretainedValue()
                record.publisher?.recordAnswered(record, ref: ref, error: error)
            },
            Unmanaged.passUnretained(record).toOpaque())
    }

    private func recordAnswered(_ record: AddressRecord, ref: DNSRecordRef?, error: DNSServiceErrorType) {
        // Not nil and equal: otherwise it is the answer to a record given up on.
        guard let current = record.ref, current == ref else { return }
        if error == kDNSServiceErr_NoError {
            record.isRegistered = true
            updateUsers(of: record)
        } else if isDaemonGone(error) {
            abandonConnection(error)
        } else {
            if let connection { DNSServiceRemoveRecord(connection, ref, 0) }
            fail(record, error)
        }
    }

    private func releaseRecord(for address: IPAddress, user: UUID) {
        guard let record = records[address] else { return }
        record.users.remove(user)
        guard record.users.isEmpty else { return }
        records[address] = nil
        if let connection, let ref = record.ref {
            DNSServiceRemoveRecord(connection, ref, 0)
        }
    }

    private func fail(_ record: AddressRecord, _ error: DNSServiceErrorType) {
        record.ref = nil
        record.isRegistered = false
        record.error = error == kDNSServiceErr_NameConflict
            ? "Another device on the network already uses the name \(record.address.proxyLabel).local for a different address. Turn off the other announcer, then turn this announcement off and on."
            : describe(error)
        updateUsers(of: record)
    }

    /// The daemon dropped us, and with us every record on the connection. The
    /// next record gets a new connection.
    private func abandonConnection(_ error: DNSServiceErrorType) {
        guard let connection else { return }
        self.connection = nil
        let lost = Array(records.values)
        lost.forEach { fail($0, error) }
        // Later, because this runs inside one of its callbacks.
        queue.async {
            DNSServiceRefDeallocate(connection)
            withExtendedLifetime(lost) {}
        }
    }

    private func updateUsers(of record: AddressRecord) {
        record.users.compactMap { registrations[$0] }.forEach(update)
    }
}

/// One `publish`. C holds a pointer to it until `deallocate`.
private final class Registration {
    let token = UUID()
    let spec: ServiceSpec
    let onState: (PublishState) -> Void
    weak var publisher: DNSSDPublisher?
    var ref: DNSServiceRef?
    var name: String?
    var error: String?
    var reported: PublishState?

    init(spec: ServiceSpec, onState: @escaping (PublishState) -> Void, publisher: DNSSDPublisher) {
        self.spec = spec
        self.onState = onState
        self.publisher = publisher
    }

    func deallocate() {
        if let ref { DNSServiceRefDeallocate(ref) }
        ref = nil
    }
}

/// The A or AAAA record of one address, shared by its users.
private final class AddressRecord {
    let address: IPAddress
    weak var publisher: DNSSDPublisher?
    var users: Set<UUID> = []
    var ref: DNSRecordRef?
    var isRegistered = false
    var error: String?

    init(address: IPAddress, publisher: DNSSDPublisher) {
        self.address = address
        self.publisher = publisher
    }
}

private func isDaemonGone(_ error: DNSServiceErrorType) -> Bool {
    error == kDNSServiceErr_DefunctConnection || error == kDNSServiceErr_ServiceNotRunning
}

private func describe(_ error: DNSServiceErrorType) -> String {
    switch Int(error) {
    case kDNSServiceErr_DefunctConnection:
        return "The system's Bonjour service dropped this announcement. Turn it off and on to announce it again."
    case kDNSServiceErr_ServiceNotRunning:
        return "The system's Bonjour service is not running. Restart this device, then try again."
    case kDNSServiceErr_PolicyDenied, kDNSServiceErr_NoAuth:
        return "This app is not allowed to use the local network. Allow it in the system settings under Privacy, Local Network, then turn this announcement off and on."
    case kDNSServiceErr_NameConflict:
        return "Another service on the network already uses this name. Choose a different name."
    default:
        return "The system's Bonjour service refused this announcement (error \(error)). Turn it off and on to try again."
    }
}
