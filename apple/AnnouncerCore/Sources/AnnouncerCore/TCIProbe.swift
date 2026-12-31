import Foundation
import Network

/// What a TCI server says about itself in its greeting.
public struct TCIInfo: Equatable, Sendable {
    public var protocolName: String
    public var version: String
    public var device: String

    public init(protocolName: String, version: String, device: String) {
        self.protocolName = protocolName
        self.version = version
        self.device = device
    }

    /// For "Found … on this device".
    public var serverName: String { device.isEmpty ? "a TCI server" : device }

    /// The answer of a test that found one.
    public var foundText: String {
        let what = "(\(protocolName) \(version))"
        return device.isEmpty ? "Found a TCI server \(what)" : "TCI server found: \(device) \(what)"
    }
}

public enum TCIProbeError: Error, Equatable, LocalizedError {
    case notTCI
    case unreachable(String)

    public var errorDescription: String? {
        switch self {
        case .notTCI:
            return "Something answers on this port, but it is not a TCI server."
        case .unreachable(let reason):
            return "Could not reach the server: \(reason). Check the host and port, and that the TCI server is running."
        }
    }
}

/// Reads the commands of a greeting, fed each text message as it arrives (spec §4).
public struct TCIGreetingParser {
    private var pending = ""
    private var protocolName: String?
    private var version = ""
    private var device: String?
    private var sawReady = false

    public init() {}

    public mutating func feed(_ text: String) {
        pending += text
        var commands = pending.split(separator: ";", omittingEmptySubsequences: false)
        // What follows the last ";" is a command that is not complete yet.
        pending = String(commands.removeLast())
        for command in commands {
            let parts = command.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
            let value = parts.count > 1 ? String(parts[1]) : ""
            switch trimmed(String(parts[0])).lowercased() {
            case "protocol":
                let fields = value.split(separator: ",", omittingEmptySubsequences: false).map { trimmed(String($0)) }
                protocolName = fields.first ?? ""
                version = fields.count > 1 ? fields[1] : ""
            case "device":
                device = trimmed(value)
            case "ready":
                sawReady = true
            default:
                break
            }
        }
    }

    /// nil until a `protocol` command was seen: without one it is not a TCI server.
    public var info: TCIInfo? {
        protocolName.map { TCIInfo(protocolName: $0, version: version, device: device ?? "") }
    }

    public var isDone: Bool { sawReady || (protocolName != nil && device != nil) }
}

/// Connects, reads the greeting and closes. Sends the WebSocket handshake and a
/// close frame, never a TCI command. Never takes longer than `timeout`.
/// `host` is an IP address or a full host name.
public func probeTCI(host: String, port: Int, timeout: TimeInterval = 3) async throws -> TCIInfo {
    var bare = host
    if bare.hasPrefix("["), bare.hasSuffix("]") {
        bare = String(bare.dropFirst().dropLast())
    }
    var components = URLComponents()
    components.scheme = "ws"
    components.host = bare.contains(":") ? "[\(bare)]" : bare
    components.port = port
    components.path = "/"
    guard (1...65535).contains(port), !bare.isEmpty, let url = components.url else {
        throw TCIProbeError.unreachable("the host or port is not valid")
    }
    let session = ProbeSession(url: url)
    return try await withCheckedThrowingContinuation { continuation in
        session.start(timeout: timeout, continuation: continuation)
    }
}

/// How long the reading goes on after the handshake.
private let greetingWindow: TimeInterval = 2
/// How long the server gets to answer our close frame.
private let closeWindow: TimeInterval = 0.3

/// One probe. Everything after `start` runs on `queue`.
private final class ProbeSession: @unchecked Sendable {
    private let queue = DispatchQueue(label: "AnnouncerCore.probe")
    private let connection: NWConnection
    private let tcp = TCPFlag()
    private var continuation: CheckedContinuation<TCIInfo, Error>?
    private var parser = TCIGreetingParser()
    private var deadline = DispatchTime.now()
    private var closing = false
    private var failure = "no answer"
    private var timeLimit: DispatchSourceTimer?

    init(url: URL) {
        let webSocket = NWProtocolWebSocket.Options()
        webSocket.autoReplyPing = false
        webSocket.maximumMessageSize = 1 << 20
        let tap = NWProtocolFramer.Options(definition: TCPTap.definition)
        tap[TCPTap.flagKey] = tcp
        let parameters = NWParameters(tls: nil, tcp: NWProtocolTCP.Options())
        parameters.defaultProtocolStack.applicationProtocols = [webSocket, tap]
        parameters.preferNoProxies = true
        // A URL endpoint: with host and port alone the handshake has no path and fails.
        connection = NWConnection(to: .url(url), using: parameters)
    }

    func start(timeout: TimeInterval, continuation: CheckedContinuation<TCIInfo, Error>) {
        queue.async {
            self.continuation = continuation
            self.deadline = .now() + timeout
            // The handlers keep the session alive; `finish` removes them.
            self.connection.stateUpdateHandler = { state in
                self.changed(to: state)
            }
            // Strict: an ordinary timer may fire a good fraction of a second late.
            let timeLimit = DispatchSource.makeTimerSource(flags: .strict, queue: self.queue)
            timeLimit.setEventHandler { self.finish() }
            timeLimit.schedule(deadline: self.deadline, leeway: .milliseconds(10))
            timeLimit.resume()
            self.timeLimit = timeLimit
            self.connection.start(queue: self.queue)
        }
    }

    private func changed(to state: NWConnection.State) {
        switch state {
        case .ready:
            receive()
            // Early enough to close politely before the deadline.
            queue.asyncAfter(deadline: min(.now() + greetingWindow, deadline - closeWindow)) {
                self.sayGoodbye()
            }
        case .waiting(let error), .failed(let error):
            failure = unreachableReason(error)
            finish()
        default:
            break
        }
    }

    private func receive() {
        connection.receiveMessage { data, context, _, error in
            guard self.continuation != nil else { return }
            let metadata = context?.protocolMetadata(definition: NWProtocolWebSocket.definition)
                as? NWProtocolWebSocket.Metadata
            // After our close frame the rest of the greeting is read and dropped.
            if metadata?.opcode == .text, let data, !self.closing {
                self.parser.feed(String(decoding: data, as: UTF8.self))
                if self.parser.isDone { self.sayGoodbye() }
            }
            if error != nil || metadata == nil {
                self.finish()
            } else if metadata?.opcode == .close {
                // Either the answer to our close frame, or the server's own.
                if self.closing { self.finish() } else { self.sayGoodbye() }
            } else {
                self.receive()
            }
        }
    }

    /// Sends the close frame and gives the server a moment to answer, so that it
    /// is not reset while it is still sending.
    private func sayGoodbye() {
        guard continuation != nil, !closing else { return }
        closing = true
        let close = NWProtocolWebSocket.Metadata(opcode: .close)
        close.closeCode = .protocolCode(.normalClosure)
        connection.send(content: nil,
                        contentContext: NWConnection.ContentContext(identifier: "close", metadata: [close]),
                        isComplete: true, completion: .idempotent)
        queue.asyncAfter(deadline: .now() + closeWindow) { self.finish() }
    }

    private func finish() {
        guard let continuation else { return }
        self.continuation = nil
        connection.stateUpdateHandler = nil
        connection.cancel()
        timeLimit?.cancel()
        timeLimit = nil
        if let info = parser.info {
            continuation.resume(returning: info)
        } else if tcp.connected {
            continuation.resume(throwing: TCIProbeError.notTCI)
        } else {
            continuation.resume(throwing: TCIProbeError.unreachable(failure))
        }
    }
}

/// Why there was no connection, as part of the sentence of `TCIProbeError.unreachable`.
func unreachableReason(_ error: NWError) -> String {
    switch error {
    case .posix(.ECONNREFUSED): return "the connection was refused"
    case .posix(.ETIMEDOUT): return "it did not answer in time"
    case .posix(.EHOSTUNREACH), .posix(.ENETUNREACH), .posix(.EHOSTDOWN), .posix(.ENETDOWN):
        return "there is no way to it from this network"
    case .dns: return "the host name was not found"
    default: return "the connection failed"
    }
}

private final class TCPFlag: @unchecked Sendable {
    var connected = false
}

/// Sits between TCP and WebSocket and passes everything through. It is started
/// when TCP is connected, which `NWConnection` does not report by itself, and
/// which tells a silent server from an unreachable one.
private final class TCPTap: NWProtocolFramerImplementation {
    static let label = "TCPTap"
    static let flagKey = "flag"
    static let definition = NWProtocolFramer.Definition(implementation: TCPTap.self)

    init(framer: NWProtocolFramer.Instance) {}

    func start(framer: NWProtocolFramer.Instance) -> NWProtocolFramer.StartResult {
        (framer.options[Self.flagKey] as? TCPFlag)?.connected = true
        framer.passThroughInput()
        framer.passThroughOutput()
        return .ready
    }

    func handleInput(framer: NWProtocolFramer.Instance) -> Int { 0 }
    func handleOutput(framer: NWProtocolFramer.Instance, message: NWProtocolFramer.Message,
                      messageLength: Int, isComplete: Bool) {}
    func wakeup(framer: NWProtocolFramer.Instance) {}
    func stop(framer: NWProtocolFramer.Instance) -> Bool { true }
    func cleanup(framer: NWProtocolFramer.Instance) {}
}
