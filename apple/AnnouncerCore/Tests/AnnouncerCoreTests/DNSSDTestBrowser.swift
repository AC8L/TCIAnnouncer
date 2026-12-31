import Foundation
import dnssd

/// Looks at the network through the system's Bonjour, as a client would.
enum DNSSDTestBrowser {
    /// The instance names listed after browsing for `seconds`.
    static func browse(type: String = "_tci._tcp", for seconds: TimeInterval) async -> Set<String> {
        Set(await listings(type: type, for: seconds).map(\.name))
    }

    struct Listing: Hashable {
        let name: String
        let interface: UInt32
    }

    /// The same, once per interface the instance is seen on.
    static func listings(type: String = "_tci._tcp", for seconds: TimeInterval) async -> Set<Listing> {
        let query = Query<Set<Listing>>(initial: [])
        return await query.run(for: seconds) { ref, context in
            DNSServiceBrowse(&ref, 0, 0, type, "local.", { _, flags, interface, error, name, _, _, context in
                guard error == kDNSServiceErr_NoError, let name, let context else { return }
                let query = Query<Set<Listing>>.from(context)
                let listing = Listing(name: String(cString: name), interface: interface)
                if flags & DNSServiceFlags(kDNSServiceFlagsAdd) != 0 {
                    query.value.insert(listing)
                } else {
                    query.value.remove(listing)
                }
            }, context)
        }
    }

    /// The SRV record of an instance; nil when nothing answers in time.
    static func resolve(instance: String, timeout: TimeInterval = 3) async -> (hostTarget: String, port: Int)? {
        let query = Query<(hostTarget: String, port: Int)?>(initial: nil)
        return await query.run(for: timeout) { ref, context in
            DNSServiceResolve(&ref, 0, 0, instance, "_tci._tcp", "local.", { _, _, _, error, _, host, port, _, _, context in
                guard error == kDNSServiceErr_NoError, let host, let context else { return }
                let query = Query<(hostTarget: String, port: Int)?>.from(context)
                query.value = (String(cString: host), Int(UInt16(bigEndian: port)))
                query.finish()
            }, context)
        }
    }

    /// The IPv4 address of a host name; nil when nothing answers in time.
    static func address(of host: String, timeout: TimeInterval = 1) async -> String? {
        let query = Query<String?>(initial: nil)
        return await query.run(for: timeout) { ref, context in
            DNSServiceGetAddrInfo(&ref, 0, 0, DNSServiceProtocol(kDNSServiceProtocol_IPv4), host,
                                  { _, flags, _, error, _, address, _, context in
                guard error == kDNSServiceErr_NoError, flags & DNSServiceFlags(kDNSServiceFlagsAdd) != 0,
                      let address, let context else { return }
                var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
                guard getnameinfo(address, socklen_t(address.pointee.sa_len), &text, socklen_t(text.count),
                                  nil, 0, NI_NUMERICHOST) == 0 else { return }
                let query = Query<String?>.from(context)
                query.value = String(cString: text)
                query.finish()
            }, context)
        }
    }
}

/// One `dns_sd` operation. Everything but `run` happens on `queue`.
private final class Query<Value>: @unchecked Sendable {
    var value: Value
    private let queue = DispatchQueue(label: "AnnouncerCoreTests.dnssd")
    private var ref: DNSServiceRef?
    private var continuation: CheckedContinuation<Value, Never>?

    init(initial: Value) {
        value = initial
    }

    static func from(_ context: UnsafeMutableRawPointer) -> Query {
        Unmanaged<Query>.fromOpaque(context).takeUnretainedValue()
    }

    func run(for seconds: TimeInterval,
             start: @escaping (inout DNSServiceRef?, UnsafeMutableRawPointer) -> DNSServiceErrorType) async -> Value {
        await withCheckedContinuation { continuation in
            queue.async {
                self.continuation = continuation
                let error = start(&self.ref, Unmanaged.passUnretained(self).toOpaque())
                guard error == kDNSServiceErr_NoError, let ref = self.ref else { return self.finish() }
                DNSServiceSetDispatchQueue(ref, self.queue)
                // This block also keeps the query alive while C holds a pointer to it.
                self.queue.asyncAfter(deadline: .now() + seconds) { self.finish() }
            }
        }
    }

    func finish() {
        guard let continuation else { return }
        self.continuation = nil
        if let ref {
            DNSServiceRefDeallocate(ref)
        }
        ref = nil
        continuation.resume(returning: value)
    }
}
