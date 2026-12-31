import Network
import XCTest
@testable import AnnouncerCore

final class TCIProbeTests: XCTestCase {
    private func startFake(_ behaviour: FakeTCIServer.Behaviour) throws -> FakeTCIServer {
        let server = try FakeTCIServer(behaviour)
        addTeardownBlock { server.stop() }
        return server
    }

    private func probe(_ server: FakeTCIServer) async throws -> TCIInfo {
        try await probeTCI(host: "127.0.0.1", port: server.port)
    }

    private func assertFails(port: Int, _ expected: (TCIProbeError) -> Bool, within seconds: TimeInterval = 3.5,
                             file: StaticString = #filePath, line: UInt = #line) async {
        let start = Date()
        do {
            let info = try await probeTCI(host: "127.0.0.1", port: port)
            XCTFail("found \(info)", file: file, line: line)
        } catch {
            guard let probeError = error as? TCIProbeError, expected(probeError) else {
                return XCTFail("wrong error: \(error)", file: file, line: line)
            }
            XCTAssertFalse(probeError.localizedDescription.isEmpty, file: file, line: line)
        }
        XCTAssertLessThan(-start.timeIntervalSinceNow, seconds, file: file, line: line)
    }

    private func assertNotTCI(_ behaviour: FakeTCIServer.Behaviour,
                              file: StaticString = #filePath, line: UInt = #line) async throws {
        let server = try startFake(behaviour)
        await assertFails(port: server.port, { $0 == .notTCI }, file: file, line: line)
    }

    func testSmartSDRGreeting() async throws {
        let server = try startFake(.greeting(["protocol:CommonRadio,2.1;", "device:FLEX-6700;", "receive_only:false;"]))
        let info = try await probe(server)
        XCTAssertEqual(info, TCIInfo(protocolName: "CommonRadio", version: "2.1", device: "FLEX-6700"))
    }

    func testOneFrameManyCommands() async throws {
        let server = try startFake(.greeting(["PROTOCOL:ExpertSDR3,1.9;device:SunSDR2DX;ready;"]))
        let info = try await probe(server)
        XCTAssertEqual(info, TCIInfo(protocolName: "ExpertSDR3", version: "1.9", device: "SunSDR2DX"))
    }

    func testNoDeviceIsStillTCI() async throws {
        let server = try startFake(.greeting(["protocol:ExpertSDR3,1.9;", "ready;"]))
        let info = try await probe(server)
        XCTAssertEqual(info, TCIInfo(protocolName: "ExpertSDR3", version: "1.9", device: ""))
    }

    func testStopsAtReady() async throws {
        let server = try startFake(.greeting(["protocol:X,1;", "ready;"]))
        let start = Date()
        _ = try await probe(server)
        XCTAssertLessThan(-start.timeIntervalSinceNow, 1)
    }

    /// Without device or ready, the reading ends 2 s after the handshake.
    func testGreetingThatNeverEndsIsCutShort() async throws {
        let server = try startFake(.greeting(["protocol:X,1;"]))
        let start = Date()
        let info = try await probe(server)
        XCTAssertEqual(info.protocolName, "X")
        XCTAssertLessThan(-start.timeIntervalSinceNow, 3)
    }

    func testHTTPPageIsNotTCI() async throws {
        try await assertNotTCI(.httpPage)
    }

    func testBigFrameIsNotTCI() async throws {
        try await assertNotTCI(.bigFrame)
    }

    func testCloseAfterHandshakeIsNotTCI() async throws {
        try await assertNotTCI(.closeAfterHandshake)
    }

    func testSilentServerTimesOut() async throws {
        try await assertNotTCI(.silent)
    }

    func testRefused() async throws {
        let server = try FakeTCIServer(.silent)
        server.stop()
        await assertFails(port: server.port) {
            if case .unreachable = $0 { return true }
            return false
        }
    }

    func testPortOutOfRangeIsUnreachable() async {
        for port in [0, 65536] {
            await assertFails(port: port) {
                if case .unreachable = $0 { return true }
                return false
            }
        }
    }

    func testSendsNoTCICommand() async throws {
        let server = try startFake(.greeting(["protocol:CommonRadio,2.1;", "device:FLEX-6700;"]))
        _ = try await probe(server)
        try await Task.sleep(nanoseconds: 200_000_000)
        // Exactly one masked close frame: opcode 8, mask bit, 4 bytes of mask.
        let sent = [UInt8](server.received)
        XCTAssertGreaterThanOrEqual(sent.count, 6, "\(sent)")
        guard sent.count >= 6 else { return }
        XCTAssertEqual(sent[0], 0x88)
        XCTAssertEqual(sent[1] & 0x80, 0x80)
        XCTAssertEqual(sent.count, 6 + Int(sent[1] & 0x7f), "\(sent)")
    }

    func testParserJoinsACommandSplitAcrossMessages() {
        var parser = TCIGreetingParser()
        parser.feed("protocol:Exper")
        XCTAssertNil(parser.info)
        parser.feed("tSDR3,1.9;dev")
        XCTAssertEqual(parser.info, TCIInfo(protocolName: "ExpertSDR3", version: "1.9", device: ""))
        XCTAssertFalse(parser.isDone)
        parser.feed("ice:SunSDR2DX;")
        XCTAssertEqual(parser.info?.device, "SunSDR2DX")
        XCTAssertTrue(parser.isDone)
    }

    func testParserIgnoresTheCaseOfCommandNames() {
        var parser = TCIGreetingParser()
        parser.feed("Device:FLEX-6700;PROTOCOL:CommonRadio,2.1;")
        XCTAssertEqual(parser.info, TCIInfo(protocolName: "CommonRadio", version: "2.1", device: "FLEX-6700"))
        XCTAssertTrue(parser.isDone)
    }

    func testParserTrimsValues() {
        var parser = TCIGreetingParser()
        parser.feed("protocol: ExpertSDR3 , 1.9 ,extra;device: SunSDR2 DX ;")
        XCTAssertEqual(parser.info, TCIInfo(protocolName: "ExpertSDR3", version: "1.9", device: "SunSDR2 DX"))
    }

    /// The user reads the reason inside a sentence: never the system's own text, and no second period.
    func testUnreachableReasonsArePlain() {
        let table: [(NWError, String)] = [
            (.posix(.ECONNREFUSED), "the connection was refused"),
            (.posix(.ETIMEDOUT), "it did not answer in time"),
            (.posix(.EHOSTUNREACH), "there is no way to it from this network"),
            (.posix(.ENETUNREACH), "there is no way to it from this network"),
            (.posix(.EHOSTDOWN), "there is no way to it from this network"),
            (.posix(.ENETDOWN), "there is no way to it from this network"),
            (.dns(-65554), "the host name was not found"),
            (.posix(.ECONNRESET), "the connection failed"),
            (.tls(-9800), "the connection failed"),
        ]
        for (error, want) in table {
            let reason = unreachableReason(error)
            XCTAssertEqual(reason, want, "\(error)")
            XCTAssertFalse(TCIProbeError.unreachable(reason).localizedDescription.contains(".."))
        }
    }

    func testAServerWithoutADeviceNameIsStillNamed() {
        let named = TCIInfo(protocolName: "CommonRadio", version: "2.1", device: "FLEX-6700")
        XCTAssertEqual(named.serverName, "FLEX-6700")
        XCTAssertEqual(named.foundText, "TCI server found: FLEX-6700 (CommonRadio 2.1)")
        let unnamed = TCIInfo(protocolName: "ExpertSDR3", version: "1.9", device: "")
        XCTAssertEqual(unnamed.serverName, "a TCI server")
        XCTAssertEqual(unnamed.foundText, "Found a TCI server (ExpertSDR3 1.9)")
    }

    func testParserStopsAtReady() {
        var parser = TCIGreetingParser()
        parser.feed("READY;")
        XCTAssertTrue(parser.isDone)
        XCTAssertNil(parser.info, "no protocol command, so not a TCI server")
    }
}
