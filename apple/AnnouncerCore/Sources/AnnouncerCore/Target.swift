import Foundation
#if os(macOS)
import SystemConfiguration
#endif

/// An IP address in its canonical form. IPv4-mapped IPv6 is held as IPv4.
public struct IPAddress: Equatable, Hashable, Sendable {
    /// Canonical text: "192.168.1.50", "2001:db8::10".
    public let text: String
    /// 4 or 16 bytes.
    public let bytes: [UInt8]

    public var isIPv6: Bool { bytes.count == 16 }

    /// The host label of the proxy address record, e.g. "tci-192-168-1-50".
    public var proxyLabel: String {
        let label = "tci-" + String(text.map { $0 == "." || $0 == ":" ? "-" : $0 })
        // A DNS label cannot end in "-" (an address ending in "::").
        return label.hasSuffix("-") ? label + "0" : label
    }

    /// Returns nil when `literal` is not an IP address. IPv4 is taken only in
    /// plain dotted form, without leading zeros.
    init?(_ literal: String) {
        var v4 = [UInt8](repeating: 0, count: 4)
        var v6 = [UInt8](repeating: 0, count: 16)
        if inet_pton(AF_INET, literal, &v4) == 1 {
            guard Self.format(v4) == literal else { return nil }
            bytes = v4
        } else if inet_pton(AF_INET6, literal, &v6) == 1 {
            let isMapped = v6[0..<10].allSatisfy { $0 == 0 } && v6[10] == 0xff && v6[11] == 0xff
            bytes = isMapped ? Array(v6[12...]) : v6
        } else {
            return nil
        }
        text = Self.format(bytes)
    }

    var isUnspecified: Bool { bytes.allSatisfy { $0 == 0 } }

    var isLoopback: Bool {
        isIPv6 ? bytes.dropLast().allSatisfy { $0 == 0 } && bytes.last == 1 : bytes[0] == 127
    }

    private static func format(_ bytes: [UInt8]) -> String {
        var buffer = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
        let family = bytes.count == 4 ? AF_INET : AF_INET6
        _ = inet_ntop(family, bytes, &buffer, socklen_t(buffer.count))
        return String(cString: buffer)
    }
}

/// Where an announcement points (spec §3).
public enum AnnounceTarget: Equatable, Sendable {
    /// This machine.
    case local
    /// Another machine, by address: announced with a proxy address record.
    case ip(IPAddress)
    /// Another machine, by name: lower-case, fully qualified, no trailing dot.
    case hostname(String)
}

public struct TargetError: Error, Equatable, LocalizedError {
    public let message: String
    public var errorDescription: String? { message }
}

/// Classifies what the user typed in the host field (spec §3).
public func classifyHost(_ host: String) throws -> AnnounceTarget {
    let text = normalizedHost(host)
    if text.isEmpty || text.lowercased() == "localhost" {
        return .local
    }
    if text.unicodeScalars.contains(where: { $0 == "/" || $0.properties.isWhitespace }) {
        throw TargetError(message: "Enter only a host name or IP address, without spaces or \"/\".")
    }
    if let percent = text.firstIndex(of: "%"), IPAddress(String(text[..<percent])) != nil {
        throw TargetError(message: "An IPv6 zone (the part after \"%\") cannot be announced. Use an address without a zone.")
    }
    if let address = IPAddress(text) {
        if address.isUnspecified {
            throw TargetError(message: "\(address.text) is not the address of a machine. Enter the server's address, or localhost.")
        }
        return address.isLoopback ? .local : .ip(address)
    }
    if looksLikeHostAndPort(text) {
        throw TargetError(message: "Enter the host without a port: the port goes in its own field.")
    }
    return .hostname(try fullHostname(text))
}

/// Trims spaces, drops one pair of surrounding brackets and one trailing dot.
func normalizedHost(_ host: String) -> String {
    var text = trimmed(host)
    if text.hasPrefix("["), text.hasSuffix("]") {
        text = String(text.dropFirst().dropLast())
    }
    if text.hasSuffix(".") {
        text.removeLast()
    }
    return text
}

/// "name:123" or "[v6]:123".
private func looksLikeHostAndPort(_ text: String) -> Bool {
    let parts = text.split(separator: ":", omittingEmptySubsequences: false)
    guard parts.count >= 2, let tail = parts.last, !tail.isEmpty,
          tail.allSatisfy({ $0.isASCII && $0.isNumber }) else { return false }
    return parts.count == 2 || (text.hasPrefix("[") && parts[parts.count - 2].hasSuffix("]"))
}

private func fullHostname(_ text: String) throws -> String {
    let labels = text.split(separator: ".", omittingEmptySubsequences: false)
    for label in labels {
        let valid = (1...63).contains(label.utf8.count)
            && !label.hasPrefix("-") && !label.hasSuffix("-")
            && label.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") }
        if !valid {
            throw TargetError(message: "\"\(text)\" is not a valid host name or IP address. A name uses letters, digits, \"-\" and \".\".")
        }
    }
    if labels.last?.allSatisfy(\.isNumber) == true {
        throw TargetError(message: "\"\(text)\" is not a complete IP address. An IPv4 address has four numbers, each 0 to 255.")
    }
    let name = text.lowercased()
    let full = labels.count == 1 ? name + ".local" : name
    if full.utf8.count > 253 {
        throw TargetError(message: "The host name is too long. The most is 253 characters.")
    }
    return full
}

public func validatePort(_ port: Int) throws {
    if !(1...65535).contains(port) {
        throw TargetError(message: "The port must be a number from 1 to 65535.")
    }
}

private let maxNameBytes = 63

/// Returns the instance name as it is announced: trimmed, 1 to 63 bytes, no control characters.
public func normalizeInstanceName(_ name: String) throws -> String {
    let text = trimmed(name)
    if text.isEmpty {
        throw TargetError(message: "Enter a name.")
    }
    if text.utf8.count > maxNameBytes {
        throw TargetError(message: "The name is too long. The most is \(maxNameBytes) bytes (fewer letters if they have accents).")
    }
    if text.unicodeScalars.contains(where: isControl) {
        throw TargetError(message: "The name cannot contain control characters such as tabs or line breaks.")
    }
    if text.hasSuffix(".") {
        // The Go program's responder cannot announce it, and the rules are the same.
        throw TargetError(message: "The name cannot end with a dot.")
    }
    return text
}

/// The name prefilled for a new announcement (spec §3).
public func suggestName(device: String, target: AnnounceTarget, machine: String) -> String {
    // U+FFFD stands for bytes that were not valid UTF-8.
    var cleaned = String.UnicodeScalarView()
    cleaned.append(contentsOf: device.unicodeScalars.filter { !isControl($0) && $0 != "\u{FFFD}" })
    var dev = trimmedEnd(trimmed(String(cleaned)))
    if dev.isEmpty {
        dev = "TCI"
    }
    let name: String
    switch target {
    case .local: name = machine.isEmpty ? dev : "\(dev) on \(machine)"
    case .ip(let address): name = "\(dev) at \(address.text)"
    case .hostname(let host): name = "\(dev) at \(shortHostname(host))"
    }
    var result = String.UnicodeScalarView()
    var bytes = 0
    for scalar in name.unicodeScalars {
        bytes += String(scalar).utf8.count
        if bytes > maxNameBytes { break }
        result.append(scalar)
    }
    return trimmedEnd(String(result))
}

/// A host name up to its first dot.
public func shortHostname(_ h: String) -> String {
    String(h.prefix { $0 != "." })
}

/// This machine's name without a domain, for suggested names. Looks nothing up
/// on the network, unlike `ProcessInfo.hostName`, which can block for seconds.
public func localMachineName() -> String {
    #if os(macOS)
    if let name = SCDynamicStoreCopyLocalHostName(nil) as String?, !name.isEmpty {
        return name
    }
    #endif
    var buffer = [CChar](repeating: 0, count: 256)
    guard gethostname(&buffer, buffer.count - 1) == 0 else { return "" }
    return shortHostname(String(cString: buffer))
}

private func isControl(_ scalar: Unicode.Scalar) -> Bool {
    scalar.properties.generalCategory == .control
}

/// Drops white space and dots from the end: a name cannot end with a dot.
private func trimmedEnd(_ text: String) -> String {
    var scalars = text.unicodeScalars[...]
    while let last = scalars.last, last == "." || last.properties.isWhitespace { scalars.removeLast() }
    return String(scalars)
}

/// Trims white space by Unicode scalar.
func trimmed(_ text: String) -> String {
    var scalars = text.unicodeScalars[...]
    while scalars.first?.properties.isWhitespace == true { scalars.removeFirst() }
    while scalars.last?.properties.isWhitespace == true { scalars.removeLast() }
    return String(scalars)
}
