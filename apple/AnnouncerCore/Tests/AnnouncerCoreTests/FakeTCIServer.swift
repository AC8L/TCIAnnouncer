import CryptoKit
import Foundation
import Network

/// A TCP server on 127.0.0.1 that speaks just enough WebSocket, by hand, to
/// behave like a TCI server or to misbehave.
final class FakeTCIServer: @unchecked Sendable {
    enum Behaviour {
        /// Handshake, then one text frame per message; the connection stays open.
        case greeting([String])
        /// Answers 200 with an HTML page.
        case httpPage
        /// Accepts and says nothing.
        case silent
        /// Handshake, then the header of a text frame of 2 MiB.
        case bigFrame
        /// Handshake, then closes the TCP connection.
        case closeAfterHandshake
    }

    private(set) var port = 0

    private let behaviour: Behaviour
    private let queue = DispatchQueue(label: "FakeTCIServer")
    private let listener: NWListener
    private var connections: [NWConnection] = []
    private var afterHandshake = Data()

    /// What the client sent after the handshake.
    var received: Data { queue.sync { afterHandshake } }

    init(_ behaviour: Behaviour) throws {
        self.behaviour = behaviour
        let parameters = NWParameters.tcp
        parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: .any)
        listener = try NWListener(using: parameters)
        let ready = DispatchSemaphore(value: 0)
        listener.stateUpdateHandler = { state in
            if case .ready = state { ready.signal() }
        }
        listener.newConnectionHandler = { [weak self] connection in
            self?.accept(connection)
        }
        listener.start(queue: queue)
        guard ready.wait(timeout: .now() + 5) == .success, let port = listener.port else {
            listener.cancel()
            throw POSIXError(.EADDRNOTAVAIL)
        }
        self.port = Int(port.rawValue)
    }

    /// Returns once the port is closed again.
    func stop() {
        let cancelled = DispatchSemaphore(value: 0)
        queue.async {
            self.connections.forEach { $0.cancel() }
            self.connections = []
            self.listener.stateUpdateHandler = { state in
                if case .cancelled = state { cancelled.signal() }
            }
            self.listener.cancel()
        }
        _ = cancelled.wait(timeout: .now() + 5)
    }

    private func accept(_ connection: NWConnection) {
        connections.append(connection)
        connection.start(queue: queue)
        read(connection, request: Data(), upgraded: false)
    }

    private func read(_ connection: NWConnection, request: Data, upgraded: Bool) {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 65536) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            var request = request
            var upgraded = upgraded
            if let data {
                if upgraded {
                    afterHandshake.append(data)
                } else {
                    request.append(data)
                    if let end = request.range(of: Data("\r\n\r\n".utf8)) {
                        upgraded = true
                        afterHandshake.append(request[end.upperBound...])
                        answer(connection, to: String(decoding: request, as: UTF8.self))
                    }
                }
            }
            if !isComplete && error == nil {
                read(connection, request: request, upgraded: upgraded)
            }
        }
    }

    private func answer(_ connection: NWConnection, to request: String) {
        switch behaviour {
        case .silent:
            break
        case .httpPage:
            let page = "<html>hello</html>"
            send(connection, Data("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: \(page.utf8.count)\r\n\r\n\(page)".utf8),
                 thenClose: true)
        case .closeAfterHandshake:
            send(connection, handshake(for: request), thenClose: true)
        case .bigFrame:
            // Text frame, 64-bit length 0x200000.
            send(connection, handshake(for: request) + Data([0x81, 127, 0, 0, 0, 0, 0, 0x20, 0, 0]))
        case .greeting(let messages):
            send(connection, messages.reduce(into: handshake(for: request)) { $0.append(textFrame($1)) })
        }
    }

    private func send(_ connection: NWConnection, _ data: Data, thenClose: Bool = false) {
        connection.send(content: data, completion: .contentProcessed { _ in
            if thenClose { connection.cancel() }
        })
    }

    private func handshake(for request: String) -> Data {
        let key = request.components(separatedBy: "\r\n")
            .first { $0.lowercased().hasPrefix("sec-websocket-key:") }?
            .split(separator: ":", maxSplits: 1).last?
            .trimmingCharacters(in: .whitespaces) ?? ""
        let digest = Insecure.SHA1.hash(data: Data((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").utf8))
        return Data("""
            HTTP/1.1 101 Switching Protocols\r
            Upgrade: websocket\r
            Connection: Upgrade\r
            Sec-WebSocket-Accept: \(Data(digest).base64EncodedString())\r
            \r

            """.utf8)
    }

    private func textFrame(_ text: String) -> Data {
        let payload = Data(text.utf8)
        precondition(payload.count <= 0xffff)
        var frame = Data([0x81])
        if payload.count < 126 {
            frame.append(UInt8(payload.count))
        } else {
            frame.append(contentsOf: [126, UInt8(payload.count >> 8), UInt8(payload.count & 0xff)])
        }
        return frame + payload
    }
}
