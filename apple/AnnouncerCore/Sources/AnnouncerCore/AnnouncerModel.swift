import Combine
import Foundation
import Network

/// How one announcement is doing. Texts that do not apply are empty.
public struct EntryStatus: Equatable, Sendable {
    public enum Kind: Sendable { case disabled, starting, announcing, error }

    public var kind: Kind
    /// The name really announced, which Bonjour may have changed.
    public var announcedName: String
    /// "<host>:<port>" as clients get it.
    public var target: String
    public var error: String

    public init(kind: Kind, announcedName: String = "", target: String = "", error: String = "") {
        self.kind = kind
        self.announcedName = announcedName
        self.target = target
        self.error = error
    }
}

/// The text of the form's fields.
public struct Draft: Equatable, Sendable {
    public var name: String
    public var host: String
    public var port: String

    public init(name: String, host: String, port: String) {
        self.name = name
        self.host = host
        self.port = port
    }
}

/// What the app shows and does: the saved announcements, how each is doing, and
/// the TCI servers found on this machine.
@MainActor
public final class AnnouncerModel: ObservableObject {
    @Published public private(set) var announcements: [Announcement]
    /// By `Announcement.id`.
    @Published public private(set) var statuses: [String: EntryStatus]
    @Published public private(set) var detected: [FoundServer] = []

    private let store: AnnouncementStore
    private let publisher: ServicePublishing
    private let machineName: String
    private let detect: () async -> [FoundServer]
    private let probe: (String, Int) async throws -> TCIInfo

    /// `id` tells the states of this publication from those of an earlier one.
    private struct Publication {
        let id: UUID
        let token: UUID
        let spec: ServiceSpec
    }
    /// By `Announcement.id`.
    private var publications: [String: Publication] = [:]
    private var pathMonitor: NWPathMonitor?

    public init(store: AnnouncementStore, publisher: ServicePublishing, machineName: String,
                detect: @escaping () async -> [FoundServer] = detectLocalTCI,
                probe: @escaping (String, Int) async throws -> TCIInfo = { try await probeTCI(host: $0, port: $1) }) {
        self.store = store
        self.publisher = publisher
        self.machineName = shortHostname(machineName)
        self.detect = detect
        self.probe = probe
        announcements = store.load()
        statuses = [:]
    }

    /// Publishes every enabled entry.
    public func start() {
        announcements.forEach(apply)
        watchNetwork()
    }

    /// Another network can mean another interface to announce on.
    private func watchNetwork() {
        guard pathMonitor == nil else { return }
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] _ in
            MainActor.assumeIsolated { self?.publisher.recheckInterfaces() }
        }
        monitor.start(queue: .main)
        pathMonitor = monitor
    }

    deinit {
        pathMonitor?.cancel()
    }

    public func add(_ draft: Draft) throws {
        let entry = try validated(announcement(id: "", draft, enabled: true), among: announcements)
        announcements.append(entry)
        store.save(announcements)
        apply(entry)
    }

    public func update(id: String, _ draft: Draft) throws {
        guard let index = announcements.firstIndex(where: { $0.id == id }) else { return }
        let entry = try validated(announcement(id: id, draft, enabled: announcements[index].enabled),
                                  among: announcements)
        announcements[index] = entry
        store.save(announcements)
        apply(entry)
    }

    public func setEnabled(id: String, _ on: Bool) {
        guard let index = announcements.firstIndex(where: { $0.id == id }) else { return }
        announcements[index].enabled = on
        store.save(announcements)
        apply(announcements[index])
    }

    public func delete(id: String) {
        withdraw(id)
        statuses[id] = nil
        announcements.removeAll { $0.id == id }
        store.save(announcements)
    }

    public func status(for id: String) -> EntryStatus {
        statuses[id] ?? EntryStatus(kind: .disabled)
    }

    public func refreshDetection() async {
        detected = await detect()
    }

    /// The first detected server with no local announcement on its port, as a
    /// ready-to-save draft; nil when none.
    public var prefill: (draft: Draft, found: FoundServer)? {
        let taken = announcements.filter { (try? classifyHost($0.host)) == .local }.map(\.port)
        guard let found = detected.first(where: { !taken.contains($0.port) }) else { return nil }
        let name = suggestName(device: found.info.device, target: .local, machine: machineName)
        return (Draft(name: name, host: "localhost", port: String(found.port)), found)
    }

    /// Asks the server at the draft's host and port what it is. The name is not looked at.
    public func test(_ draft: Draft) async -> Result<(info: TCIInfo, suggestedName: String), ValidationError> {
        let target: AnnounceTarget
        do {
            target = try classifyHost(draft.host)
        } catch {
            return .failure(ValidationError(field: .host, message: error.localizedDescription))
        }
        let port = portNumber(draft.port)
        do {
            try validatePort(port)
        } catch {
            return .failure(ValidationError(field: .port, message: error.localizedDescription))
        }

        let host: String
        switch target {
        case .local: host = "127.0.0.1"
        case .ip(let address): host = address.text
        case .hostname(let name): host = name
        }
        do {
            let info = try await probe(host, port)
            return .success((info, suggestName(device: info.device, target: target, machine: machineName)))
        } catch {
            return .failure(ValidationError(field: .none, message: error.localizedDescription))
        }
    }

    public func restartPublishing() {
        publisher.restartAll()
    }

    private func announcement(id: String, _ draft: Draft, enabled: Bool) -> Announcement {
        Announcement(id: id, name: draft.name, host: draft.host, port: portNumber(draft.port), enabled: enabled)
    }

    /// 0 when it is not a number, which the port rule refuses with the right message.
    private func portNumber(_ text: String) -> Int {
        Int(trimmed(text)) ?? 0
    }

    /// Makes what is published match the entry. What already matches is left alone.
    private func apply(_ entry: Announcement) {
        guard entry.enabled else {
            withdraw(entry.id)
            statuses[entry.id] = EntryStatus(kind: .disabled)
            return
        }
        let target: AnnounceTarget
        do {
            target = try classifyHost(entry.host)
            try validatePort(entry.port)
        } catch {
            // Only settings changed from outside the app get here.
            withdraw(entry.id)
            statuses[entry.id] = EntryStatus(kind: .error, error: error.localizedDescription)
            return
        }
        let spec = ServiceSpec(instance: entry.name, port: entry.port, target: target)
        guard publications[entry.id]?.spec != spec else { return }

        // First: a registration that still stands would hold the name against the new one.
        withdraw(entry.id)
        statuses[entry.id] = EntryStatus(kind: .starting)
        let id = UUID()
        let token = publisher.publish(spec) { [weak self] state in
            MainActor.assumeIsolated {
                guard let self, self.publications[entry.id]?.id == id else { return }
                self.statuses[entry.id] = Self.status(for: state, port: spec.port)
            }
        }
        publications[entry.id] = Publication(id: id, token: token, spec: spec)
    }

    private func withdraw(_ id: String) {
        if let publication = publications.removeValue(forKey: id) {
            publisher.cancel(publication.token)
        }
    }

    private static func status(for state: PublishState, port: Int) -> EntryStatus {
        switch state {
        case .starting:
            return EntryStatus(kind: .starting)
        case .announced(let name, let hostTarget):
            return EntryStatus(kind: .announcing, announcedName: name, target: "\(hostTarget):\(port)")
        case .failed(let message):
            return EntryStatus(kind: .error, error: message)
        }
    }
}
