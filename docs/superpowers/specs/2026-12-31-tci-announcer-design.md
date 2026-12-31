# TCI Announcer: design

Date: 2026-12-31

## 1. Purpose

Some TCI servers (SmartSDR for Mac, SmartSDR for iOS) do not announce
themselves by Bonjour (mDNS / DNS-SD). Some TCI clients (RadioMail 2) find
servers only by Bonjour. TCI Announcer fills the gap: it announces a TCI
server that runs on the same machine, or on another machine, so a browsing
client lists it. It is not a TCI server and it never relays TCI traffic: the
client connects straight to the server the announcement points at.

Platforms: macOS, iOS, Windows, Linux (Raspberry Pi included).

Test clients: RadioMail 2 (Bonjour only), JS8Call-Mobile (also takes a manual
address).

## 2. What is announced

Measured from a working announcer (Link705, `dns-sd -L "Link705 on <machine>"
_tci._tcp local.` gives `<machine>.local.:40001`, no TXT):

- Service type `_tci._tcp`, domain `local`.
- One PTR + SRV + (empty) TXT per announcement. No TXT keys.
- SRV port: the TCI server's port. SRV target: see §3.

## 3. Target rules (identical in the Go and Swift code)

The user gives a **host** string and a **port**. The host is classified:

Normalise first: trim spaces; drop one pair of surrounding `[` `]`; drop one
trailing dot.

| Input | Kind | What is published |
|---|---|---|
| empty, `localhost` (any case), a loopback IP (`127.0.0.0/8`, `::1`) | **local** | An ordinary registration: the SRV target is this machine's own mDNS host name, and the system answers its addresses. (The built-in responder does it differently: see "Interfaces".) |
| any other IP literal (v4 or v6; IPv4-mapped v6 is unmapped to v4) | **ip** | A proxy host record `tci-<ip>.local` (A or AAAA) with the IP, where `<ip>` is the canonical text of the address with every `.` and `:` replaced by `-`; the SRV target is that name. A label that would end in `-` (an address ending in `::`) gets `0` appended. |
| a host name | **hostname** | The SRV target is the name itself. No address record: whoever owns the name answers for it. A name with no dot gets `.local` appended. Stored lower-case. |

Rejected with a message that says why: an IPv6 zone (`fe80::1%en0`), the
unspecified addresses `0.0.0.0` and `::`, a name whose last label is all
digits (`192.168.1`, `999.1.1.1`: a mistyped IP), a label that is empty,
longer than 63 bytes, begins or ends with `-`, or has a character outside
`A-Z a-z 0-9 -`; a name longer than 253 bytes; anything with `/` or a space;
`host:port` in the host field (message: the port goes in its own field).

Test vectors (both implementations carry all of them):

| Host input | Result |
|---|---|
| `` / ` localhost ` / `LOCALHOST` / `127.0.0.1` / `127.5.6.7` / `::1` / `[::1]` | local |
| `192.168.1.50` | ip, proxy label `tci-192-168-1-50` |
| `fe80::1` | ip, proxy label `tci-fe80--1` |
| `2001:db8::` | ip, proxy label `tci-2001-db8--0` |
| `2001:DB8::10` and `[2001:db8::10]` | ip `2001:db8::10`, proxy label `tci-2001-db8--10` |
| `::ffff:192.168.1.5` | ip `192.168.1.5`, proxy label `tci-192-168-1-5` |
| `flexpad` | hostname `flexpad.local` |
| `Johns-iPad.local.` | hostname `johns-ipad.local` |
| `radio.example.com` | hostname `radio.example.com` |
| `fe80::1%en0`, `0.0.0.0`, `::`, `192.168.1`, `999.1.1.1`, `bad host`, `a..b`, `-x.com`, `x-.com`, `http://x`, `host:40001`, a 64-byte label | error |

**Port:** an integer 1 to 65535.

**Instance name** (the name a client lists): trimmed; 1 to 63 bytes of
UTF-8; no control characters; not ending with a dot (the library of the
built-in responder cannot announce such a name). Two announcements of one
announcer may not have the same name (compared without case).

**Suggested name** (prefill only, the user can change it), with `<dev>` the
TCI server's `device` value or `TCI` when unknown, truncated to 63 bytes on a
character boundary and without dots at the end:

- local: `<dev> on <machine>` (`<machine>` = this machine's host name up to
  the first dot; `<dev>` alone when the machine name is empty)
- ip: `<dev> at <ip>`
- hostname: `<dev> at <first label of the name>`

Examples: `FLEX-6700 on Mac`, `TCI at 192.168.1.50`, `FLEX-6700 at johns-ipad`.

**Limits:** at most 16 announcements.

**Shared address record:** two announcements with the same IP (different
ports) share one `tci-<ip>.local` record. Removing one keeps the record for
the other.

**Name collision:** when another service on the network already has the
instance name, the backend's own renaming is used (Bonjour, `dns_sd`:
`Name (2)`; Avahi: `Name #2`) and the name actually announced is shown to the
user. The Go program's built-in responder does **not** rename (a limit of the
library: it detects no conflicts) and reports the requested name.

**Own address:** an ip target that is one of this machine's own addresses is
announced as **local**. Where the program itself resolves a host name (the
built-in responder always; the Apple app to find the interface, see below)
and the answer is one of this machine's own addresses, that announcement is
local too. The Go program decides this for an ip target when the entry is
applied (start, add, edit), not again later.

**Interfaces.** Measured on 2026-12-31 on a Mac that also has virtual-machine
bridge interfaces: an ip announcement registered on every interface makes a
client *on the same machine* hang. Apple's Network framework connects through
an interface the service was found on; it chose a bridge interface, and the
target is not reachable through that one. Seen with the built-in responder
and with Apple's own `dns-sd -P`. Registered on the LAN interface alone
(`dns-sd -i en1 -P`), the same client connected at once. Clients on other
machines are not affected. So:

- An **ip** or **hostname** announcement is registered on **one interface:
  the one the system routes the target's address through**. It is found
  without sending anything: a UDP socket is `connect`ed to the address and
  its local address names the interface. For a host name, the name is
  resolved first, only to find the interface; `dns_sd` still publishes the
  name itself as the SRV target.
- It falls back to **all interfaces** when the name does not resolve, there
  is no route, or the interface found is loopback, point-to-point or does not
  do multicast.
- In the Apple app, a host name that resolved before and now does not (a
  sleeping iPad) keeps the interface it had; only a name that has never
  resolved is on all interfaces. (The built-in responder has no announcement
  to keep in that case: it publishes the address, so an unresolved name is
  withdrawn and shows the error, §5.1.)
- A link-local IPv6 address without its zone (`fe80::1`) does not say which
  interface it is on. It is never taken for one of this machine's own
  addresses, and it is announced on all interfaces.
- The choice is made again at least every 60 seconds, and in the Apple app also when
  the network path changes. A different answer registers the announcement
  again on the new interface.
- **local** announcements go to all interfaces (`dns_sd`, Avahi).
- **Avahi** is not changed: it publishes on the interfaces Avahi serves, and
  a client on the same Linux machine connects by ordinary routing.
- **The built-in responder never answers for the machine's own host name.**
  A second responder that answers for the name the operating system's own
  responder owns can disagree with it, and on the measured Mac the library
  announced `Mac.local` (the kernel host name) although the machine's Bonjour
  name is different. A **local** announcement in the built-in responder is
  therefore one registration on all interfaces under the program's own host
  name, `tci-<machine>.local`, with no fixed address: the library then
  answers with the addresses of the interface the question came in on
  (measured on macOS and, with two networks, on Linux). On Windows the
  library cannot tell which interface a question came in on, so there the
  registration carries all usable IPv4 addresses of the machine (from
  reading the library; not run on Windows).
  `<machine>` is this machine's host name up to the first dot, lower-cased,
  every character outside `a-z 0-9 -` replaced by `-`, leading and trailing
  `-` removed, cut to 59 bytes; `host` when nothing is left.
  It is registered again when the set of interfaces or their addresses
  changes (looked at every 10 seconds, §5.1); an announcement that did not change
  is left alone. With no usable interface the announcement waits and says so.
  A usable interface here is one with an IPv4 address: on a network with
  only IPv6 the Go program's built-in responder announces nothing local.
  (One registration per interface with that interface's address was tried
  first and measured wrong on Linux: the library answers a question on
  whatever interface it arrives, so a client was handed the address of
  another network.)
- On Linux the library also answers questions for a one-interface
  announcement that arrive on other interfaces. That is the behaviour from
  before this rule and harms nothing there.

## 4. TCI probe (identical rules in Go and Swift)

Used to detect a local server and for the "Test" button. Measured against
SmartSDR for Mac on `127.0.0.1:40001`: a WebSocket server; right after the
`101` it sends text messages, one or more `;`-terminated commands each:
`protocol:CommonRadio,2.1;` `device:FLEX-6700;` … (ExpertSDR sends
`protocol:ExpertSDR3,1.9;`, and `ready;` at the end of the greeting.)

- Connect by TCP, do a WebSocket client handshake for `/`, require `101`.
- Read text messages. Split on `;`. The command name (before `:`) compares
  without case. Take `protocol:<name>,<version>` and `device:<name>`, each
  value trimmed; anything after a second comma is not part of the version.
- Stop as soon as both are known, at a `ready` command, at a close frame, or
  2 seconds after the handshake; the whole probe never exceeds 3 seconds.
- **It is a TCI server exactly when a `protocol` command was seen.** `device`
  may stay empty. Anything else is "not a TCI server": no `101`, an HTTP
  page, a port that accepts and says nothing, a frame over 1 MiB.
- The probe sends nothing but the handshake and a close frame. Never a TCI
  command: a probe must not change the radio. After the close frame it reads
  on for up to 0.3 s, within the 3 seconds, and drops what it reads, so that a
  server that is still sending does not get a TCP reset.
- Probes run only on demand (the app starts, the user asks). Never on a
  timer: every probe is a client connection the TCI server sees.

**Local detection:** probe `127.0.0.1` on ports `40001, 50001, 40002, 50002`
at the same time (40001: ExpertSDR2, SmartSDR for Mac / iOS, Link705; 50001:
ExpertSDR3, Thetis, AetherSDR). Results in that port order. For each server
found, **loopback-only** is checked: a plain TCP connect (500 ms) to the
machine's first non-loopback IPv4 address on the same port. Refused or timed
out means loopback-only: the server cannot be reached through the address the
announcement gives, and the UI says so ("only listens on this computer's
loopback address; allow network connections in the TCI program"). No
non-loopback address: not flagged.

**Prefill:** the first server found that has no local announcement on its
port prefills the add form: host `localhost`, its port, the suggested name.
Nothing is announced until the user confirms.

## 5. Two programs

| | Go program `tci-announcer` | Apple app `TCI Announcer` |
|---|---|---|
| Platforms | Windows, Linux (Pi), macOS (as a headless / CLI alternative) | macOS 13+, iOS 16+ |
| UI | A web page it serves itself, opened in the browser | SwiftUI |
| mDNS | Linux: Avahi over D-Bus when avahi-daemon answers, else built-in responder. Windows, macOS: built-in responder | The system's Bonjour (`dns_sd` API) |
| Settings | JSON file | UserDefaults |

Why two: iOS allows mDNS only through the system's Bonjour API (raw multicast
needs an entitlement Apple grants case by case), and an iOS app needs a
native UI; a Go binary is the simplest thing to ship for Windows and a Pi,
with no cgo so every target cross-compiles from one machine. The rules of §3
and §4 are the contract that keeps the two alike.

### 5.1 Go program

- `tci-announcer [--listen 127.0.0.1:8737] [--config <file>] [--backend auto|avahi|builtin] [--no-browser] [--version]`
- Config: `<os.UserConfigDir>/tci-announcer/config.json` unless `--config`.
  `{"version":1,"announcements":[{"id":"1a2b3c4d","name":"FLEX-6700 on Mac","host":"localhost","port":40001,"enabled":true}]}`.
  A missing file is an empty config. A file that does not parse stops the
  program with a message; it is never overwritten. Written atomically.
- On start: announce every enabled entry, serve the UI, print its URL, open
  the browser (not with `--no-browser`; not on Linux without `DISPLAY` or
  `WAYLAND_DISPLAY`).
- On SIGINT / SIGTERM: withdraw every announcement (mDNS goodbye), exit 0.
- **Built-in responder** (`github.com/libp2p/zeroconf/v2`; measured on macOS:
  its records are seen by the system's own Bonjour on the same machine). It
  takes the instance name as DNS text, so the announcer escapes it first
  (`TCI at 192.0.2.30` is one label, not four); a name that cannot be sent is
  an error, never "announcing". It forces `.local` onto a host name, so a
  **hostname** target is resolved to an IP by the announcer and published as
  an **ip** target; resolved again
  every 60 s, re-published when the address changes; not resolvable: the
  entry shows the error and is tried again every 20 s. It reads the network
  interfaces only when a service is registered, so the backend compares the
  interface addresses every 10 s and, when they change (a laptop that joins
  Wi-Fi after the program started), registers again what the change touches:
  every local announcement, and a one-interface announcement whose route is
  now different (§3 "Interfaces"). Record TTL
  120 s. A proxy host name (`tci-<ip>.local`) is not answered to a direct
  A / AAAA query; the address travels as an additional record with the SRV
  answer (Apple's resolver resolved it in our check).
- **Avahi backend:** one entry group per announcement; `AddService` with the
  host of §3; `AddAddress` (flag no-reverse) for a proxy record, shared per
  IP; a collision takes `GetAlternativeServiceName` and tries again (at most
  10 times); when avahi-daemon restarts, everything is published again.
- **Web UI security:** the default listen address is loopback. Requests with
  an `Origin` whose host is not the request's `Host` are refused (403), and so
  is an API request with `Sec-Fetch-Site: cross-site`. The `Host` is always
  checked (DNS rebinding). While listening on loopback only (the address
  really listened on decides), it must be `localhost` or a loopback IP.
  Otherwise it must be an IP address, `localhost`, or this machine's name:
  the host name as the system gives it, its first part, or that with `.local`.
  The host given to `--listen` is accepted in both cases. Every answer forbids
  framing (`X-Frame-Options`, `Content-Security-Policy`), content from
  elsewhere and content-type guessing. `POST` / `PUT` need
  `Content-Type: application/json`. Bodies over 64 KiB are refused. There is
  no login: `--listen 0.0.0.0:8737` (a headless Pi) opens the page to the
  LAN, and the README says so.

HTTP API (JSON):

| Method, path | Body | Answer |
|---|---|---|
| `GET /api/state` | | `{"version","backend","hostname","announcements":[{id,name,host,port,enabled,"status":{"state","announcedName","target","error"}}]}` |
| `POST /api/announcements` | `{name,host,port,enabled}` | 201, the entry |
| `PUT /api/announcements/{id}` | `{name,host,port,enabled}` | 200, the entry |
| `DELETE /api/announcements/{id}` | | 204 |
| `GET /api/detect` | | `{"found":[{"port","device","protocol","version","loopbackOnly","suggestedName","alreadyAnnounced"}]}` |
| `POST /api/probe` | `{host,port}` | `{"ok":true,"device","protocol","version","suggestedName"}` or `{"ok":false,"error"}` |

`status.state` is `disabled`, `starting`, `announcing` or `error`.
`status.target` is `<SRV target>:<port>`. Errors: 400 `{"error","field"}`
for input, 404 for an unknown id.

### 5.2 Apple app

- One multiplatform SwiftUI target (macOS + iOS), bundle id
  `io.github.ac8l.TCIAnnouncer`, logic in a local Swift package
  `apple/AnnouncerCore` that `swift test` runs on a Mac.
- Bonjour through `dns_sd`: `DNSServiceRegister` with its `host` argument
  for the SRV target of §3, `DNSServiceRegisterRecord` for the proxy record.
- Probe through `NWConnection` with the WebSocket protocol (not `URLSession`:
  App Transport Security would refuse `ws://`).
- Settings in UserDefaults under `announcements.v1`, as a JSON **string**
  (so a launch argument can seed it in a test run). The argument's value must
  be a quoted JSON *string*, because Foundation reads a bare JSON array as a
  property list and ignores it:
  `-announcements.v1 '"[{\"id\":\"aaaaaaaa\",\"name\":\"tcia-app-mac\",\"host\":\"192.0.2.40\",\"port\":40001,\"enabled\":true}]"'`
- macOS: a window, plus a menu bar item (the announcer keeps running with
  the window closed), plus "Launch at login" (`SMAppService`). App Sandbox
  with the network client and server entitlements.
- iOS: `NSLocalNetworkUsageDescription`, `NSBonjourServices` = `_tci._tcp`.
  iOS suspends an app in the background and then drops its Bonjour
  registrations. The app registers again whenever it becomes active, and
  has a switch "Keep announcing in background", off by default, that keeps
  the app running with a silent audio session that mixes with other audio
  (`UIBackgroundModes` = `audio`). The UI and the README say what the switch
  costs (battery; not something the App Store accepts).

## 6. What is verified where

- This Mac: Go tests; the Go program against the system's Bonjour
  (`dns-sd -B/-L/-G`); the web UI in a browser; Swift package tests against
  the real mDNSResponder; the Mac app; the iOS app in the Simulator; the
  local SmartSDR TCI server for the probe.
- Docker (Linux): the Avahi backend against a real avahi-daemon
  (`scripts/test-avahi-docker.sh`).
- Not verifiable here, said so in the README: Windows at run time (compiled
  and unit-tested only; CI runs the tests on Windows), an iOS device (the
  background switch), a real Pi.

## 7. Out of scope

Relaying or proxying TCI traffic. A tray icon. Installers and signed
releases. Android. Editing another announcer's records. A login for the web
UI.
