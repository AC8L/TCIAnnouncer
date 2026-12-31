import dnssd

/// The `dns_sd` functions the publisher uses, so that tests can stand in for the daemon.
struct DNSSDCalls {
    var register = DNSServiceRegister
    var resolve = DNSServiceResolve
    var createConnection = DNSServiceCreateConnection
    var registerRecord = DNSServiceRegisterRecord
    var removeRecord = DNSServiceRemoveRecord
    var socket = DNSServiceRefSockFD
    var setQueue = DNSServiceSetDispatchQueue
    var deallocate = DNSServiceRefDeallocate
}
