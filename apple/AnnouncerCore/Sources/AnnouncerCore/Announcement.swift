import Foundation

/// One saved announcement.
public struct Announcement: Codable, Identifiable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var host: String
    public var port: Int
    public var enabled: Bool

    public init(id: String, name: String, host: String, port: Int, enabled: Bool) {
        self.id = id
        self.name = name
        self.host = host
        self.port = port
        self.enabled = enabled
    }
}

public struct ValidationError: Error, Equatable, LocalizedError {
    public enum Field: Sendable { case name, host, port, none }

    public let field: Field
    public let message: String
    public var errorDescription: String? { message }
}

public let maxAnnouncements = 16

/// Returns the entry as it is stored: trimmed name, host "" as "localhost",
/// and a new 8-hex id when `draft.id` is empty.
public func validated(_ draft: Announcement, among existing: [Announcement]) throws -> Announcement {
    var entry = draft
    let others = existing.filter { $0.id != draft.id }

    entry.name = try check(.name) { try normalizeInstanceName(draft.name) }
    entry.host = normalizedHost(draft.host).isEmpty ? "localhost" : trimmed(draft.host)
    _ = try check(.host) { try classifyHost(entry.host) }
    try check(.port) { try validatePort(entry.port) }

    if others.contains(where: { $0.name.caseInsensitiveCompare(entry.name) == .orderedSame }) {
        throw ValidationError(field: .name, message: "Another announcement is already called \"\(entry.name)\". Choose a different name.")
    }
    // An entry that is already in the list is an edit, not one more.
    if others.count == existing.count, existing.count >= maxAnnouncements {
        throw ValidationError(field: .none, message: "There can be at most \(maxAnnouncements) announcements. Remove one first.")
    }
    if entry.id.isEmpty {
        repeat {
            entry.id = String(format: "%08x", UInt32.random(in: .min ... .max))
        } while existing.contains { $0.id == entry.id }
    }
    return entry
}

/// Runs a target rule and says which field its error belongs to.
private func check<T>(_ field: ValidationError.Field, _ rule: () throws -> T) throws -> T {
    do {
        return try rule()
    } catch let error as TargetError {
        throw ValidationError(field: field, message: error.message)
    }
}

/// Keeps the announcements in UserDefaults, as a JSON string.
public final class AnnouncementStore {
    public static let defaultsKey = "announcements.v1"

    private let defaults: UserDefaults

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    /// A missing or unreadable value is an empty list.
    public func load() -> [Announcement] {
        guard let json = defaults.string(forKey: Self.defaultsKey),
              let list = try? JSONDecoder().decode([Announcement].self, from: Data(json.utf8))
        else { return [] }
        return list
    }

    public func save(_ list: [Announcement]) {
        guard let data = try? JSONEncoder().encode(list) else { return }
        defaults.set(String(decoding: data, as: UTF8.self), forKey: Self.defaultsKey)
    }
}
