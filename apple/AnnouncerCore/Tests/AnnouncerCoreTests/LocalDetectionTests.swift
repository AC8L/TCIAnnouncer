import XCTest
@testable import AnnouncerCore

final class LocalDetectionTests: XCTestCase {
    private func startFake(_ behaviour: FakeTCIServer.Behaviour) throws -> FakeTCIServer {
        let server = try FakeTCIServer(behaviour)
        addTeardownBlock { server.stop() }
        return server
    }

    private func startTCI(_ device: String) throws -> FakeTCIServer {
        try startFake(.greeting(["protocol:CommonRadio,2.1;", "device:\(device);"]))
    }

    func testCandidatePorts() {
        XCTAssertEqual(candidatePorts, [40001, 50001, 40002, 50002])
    }

    func testFindsInTheGivenOrder() async throws {
        let first = try startTCI("first")
        let second = try startTCI("second")
        let free = try FakeTCIServer(.silent)
        free.stop()
        let found = await detectLocalTCI(ports: [second.port, first.port, free.port], lanAddress: nil)
        XCTAssertEqual(found.map(\.port), [second.port, first.port])
        XCTAssertEqual(found.map(\.info.device), ["second", "first"])
    }

    func testSkipsNonTCI() async throws {
        let web = try startFake(.httpPage)
        let silent = try startFake(.silent)
        let start = Date()
        let found = await detectLocalTCI(ports: [web.port, silent.port], lanAddress: nil)
        XCTAssertEqual(found, [])
        XCTAssertLessThan(-start.timeIntervalSinceNow, 3.5)
    }

    func testLoopbackOnlyWhenTheLANAddressDoesNotAnswer() async throws {
        let server = try startTCI("radio")
        // The fake listens on 127.0.0.1 only.
        let found = await detectLocalTCI(ports: [server.port], lanAddress: "127.0.0.2")
        XCTAssertEqual(found.map(\.loopbackOnly), [true])
    }

    func testNotLoopbackOnlyWhenTheLANAddressAnswers() async throws {
        let server = try startTCI("radio")
        let found = await detectLocalTCI(ports: [server.port], lanAddress: "127.0.0.1")
        XCTAssertEqual(found.map(\.loopbackOnly), [false])
    }

    func testNotLoopbackOnlyWithoutALANAddress() async throws {
        let server = try startTCI("radio")
        let found = await detectLocalTCI(ports: [server.port], lanAddress: nil)
        XCTAssertEqual(found.map(\.loopbackOnly), [false])
    }
}
