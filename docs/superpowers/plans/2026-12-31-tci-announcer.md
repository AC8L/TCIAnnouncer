# TCI Announcer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A cross-platform utility that announces a local or remote TCI server by Bonjour (`_tci._tcp`) so RadioMail 2 and other browsing TCI clients find it, with a UI to set the server's host and port (prefilled when a local server is detected).

**Architecture:** Two programs that follow one written contract (spec §3 target rules, §4 probe rules). A cgo-free Go program `tci-announcer` (Windows, Linux / Pi, macOS headless) that serves its own web UI and publishes through Avahi (D-Bus) or a built-in responder. A SwiftUI multiplatform app (macOS, iOS) whose logic lives in a local Swift package `apple/AnnouncerCore` and publishes through the system's `dns_sd` API.

**Tech Stack:** Go (module `github.com/AC8L/TCIAnnouncer`; deps limited to `github.com/libp2p/zeroconf/v2` and `github.com/godbus/dbus/v5`), `net/http` + `embed`, vanilla HTML/CSS/JS. Swift 5.9+, SwiftUI, Network.framework, `dnssd`. Xcode 27.

**Spec:** `docs/superpowers/specs/2026-12-31-tci-announcer-design.md`. Read it before your task. Where this plan says "spec §N", the rules and exact values are there.

## Global Constraints

- Service type `_tci._tcp`, domain `local`, no TXT keys. Proxy host label `tci-<ip with . and : replaced by ->`.
- Go: no cgo. `CGO_ENABLED=0 go build ./...` must pass for `windows/amd64`, `linux/arm` (GOARM=6), `linux/arm64`, `darwin/arm64`. Third-party imports only `github.com/libp2p/zeroconf/v2` and `github.com/godbus/dbus/v5` (their own dependencies come along).
- Go packages live under `internal/`; the only program that ships is `cmd/tci-announcer` (a test driver may be a `package main` under `internal/`).
- The TCI probe sends only the WebSocket handshake and a close frame. Never a TCI command. Never on a timer.
- Detection ports, in this order: `40001, 50001, 40002, 50002`.
- Limits: 16 announcements; instance name 1 to 63 bytes; port 1 to 65535.
- Swift: package `AnnouncerCore`, platforms macOS 13 and iOS 16, no third-party packages. Bundle id `io.github.ac8l.TCIAnnouncer`.
- Tests leave no mDNS registration, listening socket or process behind. Test output is pristine (no warnings, no stray logs).
- Tests that need a real mDNS daemon or multicast are skipped unless the environment variable `TCIA_MDNS_TEST=1` is set (Go: `t.Skip`; Swift: `XCTSkip`). Everything else runs unconditionally.
- User-facing text is plain English, says what happened and what to do, no jargon the user did not type.
- Work on branch `tci-announcer`. Commit after each task's steps with a message that says what changed, ending with the line `Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>`. Never push.
- Do not touch `LICENSE`, `.remember/`, `.superpowers/`, or anything outside this repository except a scratch directory you were given.

## Review Focus

Failure modes the spec implies that are most likely to bite a user. Each has a test in the task that owns the code.

1. **Two announcements on one IP** (two ports of one remote radio): the second must not fail on the shared `tci-<ip>.local` record, and removing one must not withdraw the other's address. Tests: Task 4 (Avahi, fake connection), Task 8 (`dns_sd`, real daemon).
2. **A port that answers but is not TCI**, or accepts and says nothing (an HTTP server on 40001): the probe must end within 3 s with "not a TCI server", and detection must not list it. Tests: Task 2, Task 7.
3. **The instance name is already on the network** (a second announcer, or the server announces itself): the announcement must still go out under the backend's alternative name, and the UI must show the name really used. Tests: Task 4 (collision path), Task 8.
4. **The network is not there at start, or changes** (laptop joins Wi-Fi later, avahi-daemon restarts): announcements must come back without a restart of the program. Tests: Task 3 (interface change), Task 4 (daemon restart).
5. **Host field variants a person pastes**: `host:40001`, `ws://host`, a trailing dot, `[v6]` brackets, a mistyped IP `192.168.1`. Each is either normalised or refused with a message that says why. Tests: Task 1, Task 7 (spec §3 vectors).

---

### Task 1: Go module, target rules, config store

**Files:**
- Create: `go.mod`, `internal/target/target.go`, `internal/target/target_test.go`, `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces (package `target`):
  ```go
  type Kind int
  const ( Local Kind = iota; IP; Hostname )
  type Target struct {
      Kind Kind
      IP   netip.Addr // Kind == IP, unmapped, no zone
      Host string     // Kind == Hostname: lower-case FQDN, no trailing dot
  }
  func Classify(host string) (Target, error)          // spec §3
  func ProxyLabel(ip netip.Addr) string               // "tci-192-168-1-50"
  func (t Target) String() string                     // "localhost" | ip text | host
  func ValidatePort(port int) error
  func NormalizeName(name string) (string, error)     // trimmed; 1..63 bytes; no control chars
  func SuggestName(device string, t Target, machine string) string // spec §3
  func ShortHostname(h string) string                 // up to the first dot
  ```
- Produces (package `config`):
  ```go
  const MaxAnnouncements = 16
  type Announcement struct {
      ID      string `json:"id"`
      Name    string `json:"name"`
      Host    string `json:"host"`
      Port    int    `json:"port"`
      Enabled bool   `json:"enabled"`
  }
  type Config struct {
      Version       int            `json:"version"`
      Announcements []Announcement `json:"announcements"`
  }
  type ValidationError struct{ Field, Msg string }    // Field: "name" | "host" | "port" | ""
  func (e *ValidationError) Error() string            // Msg
  var ErrNotFound = errors.New("no such announcement")
  type Store struct{ /* mutex, path, cfg */ }
  func DefaultPath() (string, error)                  // <os.UserConfigDir>/tci-announcer/config.json
  func Open(path string) (*Store, error)
  func (s *Store) Get() Config                        // a deep copy
  func (s *Store) Add(a Announcement) (Announcement, error)
  func (s *Store) Update(id string, a Announcement) (Announcement, error)
  func (s *Store) Delete(id string) error
  ```

- [ ] **Step 1:** `go mod init github.com/AC8L/TCIAnnouncer` (keep the `go` line the toolchain writes).
- [ ] **Step 2: Failing tests for `target`.** `TestClassify` is one table that carries every row of the spec §3 vector table (kind, `IP.String()`, `Host`, `ProxyLabel`, or an error). `TestClassifyErrorsSayWhy`: the error for `host:40001` contains `port`; for `fe80::1%en0` contains `zone`; for `192.168.1` contains `IP address`. `TestNormalizeName`: `"  FLEX  "`→`"FLEX"`; `""`, `"   "`, a 64-byte string, `"a\x00b"`, `"a\nb"` → error; a 63-byte string and `"Rádio ü"` pass. `TestValidatePort`: 0, -1, 65536 error; 1, 40001, 65535 pass. `TestSuggestName`:
  ```go
  {"FLEX-6700", Target{Kind: Local}, "Mac", "FLEX-6700 on Mac"},
  {"", Target{Kind: Local}, "Mac", "TCI on Mac"},
  {"FLEX-6700", Target{Kind: Local}, "", "FLEX-6700"},
  {"", ipTarget("192.168.1.50"), "Mac", "TCI at 192.168.1.50"},
  {"FLEX-6700", Target{Kind: Hostname, Host: "johns-ipad.local"}, "Mac", "FLEX-6700 at johns-ipad"},
  ```
  plus one case with an 80-byte device of 2-byte runes: the result is valid UTF-8 and at most 63 bytes. `TestShortHostname`: `"Mac.local"`→`"Mac"`, `"pi"`→`"pi"`, `""`→`""`.
- [ ] **Step 3:** Run `go test ./internal/target/` and see it fail to compile.
- [ ] **Step 4:** Implement `internal/target/target.go` with `net/netip`. Order inside `Classify`: normalise (spec §3), refuse `/` and spaces, try `netip.ParseAddr` (zone → error, `Unmap`, unspecified → error, loopback → Local), then the `host:port` check (exactly one `:` and a numeric tail), then the hostname rules.
- [ ] **Step 5:** Run `go test ./internal/target/` and see it pass.
- [ ] **Step 6: Failing tests for `config`** (each uses `t.TempDir()`):
  - `TestOpenMissingFileIsEmpty`: `Get()` is `{Version:1}` with zero announcements, and no file is created by `Open`.
  - `TestOpenCorruptFileIsErrorAndUntouched`: a file holding `{not json` makes `Open` fail, and the file's bytes are unchanged afterwards.
  - `TestAddPersistsAndAssignsID`: `Add({Name:" FLEX ",Host:" 192.168.1.50 ",Port:40001,Enabled:true})` returns ID matching `^[0-9a-f]{8}$`, `Name=="FLEX"`, `Host=="192.168.1.50"`; a second `Open` of the same path returns the same entry.
  - `TestEmptyHostIsStoredAsLocalhost`: `Host:""` is stored as `"localhost"`.
  - `TestValidation`: bad name → `*ValidationError{Field:"name"}`; `Host:"bad host"` → `Field:"host"`; `Port:0` → `Field:"port"`; a second entry named `"flex"` when `"FLEX"` exists → `Field:"name"`, message contains `already`.
  - `TestUpdateMayKeepItsOwnName`, `TestUpdateUnknownID` (`errors.Is(err, ErrNotFound)`), `TestDeleteUnknownID`, `TestDelete`.
  - `TestLimit`: the 17th `Add` fails with a `*ValidationError` whose message contains `16`.
  - `TestGetReturnsCopy`: changing the slice returned by `Get()` does not change the next `Get()`.
  - `TestSaveIsAtomic`: after `Add`, the config directory holds exactly one file.
- [ ] **Step 7:** Run `go test ./internal/config/`, see it fail, implement `config.go` (write a temp file in the same directory, then `os.Rename`; create the directory `0o755`; file `0o644`; `Host` validated with `target.Classify`, `Name` with `target.NormalizeName`, `Port` with `target.ValidatePort`), see it pass.
- [ ] **Step 8:** `go vet ./... && go test ./...` clean. Commit: `Add target rules and config store`.

---

### Task 2: Go TCI probe and local detection

**Files:**
- Create: `internal/tciprobe/probe.go`, `internal/tciprobe/detect.go`, `internal/tciprobe/faketci_test.go`, `internal/tciprobe/probe_test.go`, `internal/tciprobe/detect_test.go`

**Interfaces:**
- Consumes: nothing from Task 1.
- Produces:
  ```go
  type Info struct{ Protocol, Version, Device string }
  var ErrNotTCI = errors.New("something answers on this port, but it is not a TCI server")
  func Probe(ctx context.Context, host string, port int) (Info, error) // spec §4; host is an IP or a name
  var CandidatePorts = []int{40001, 50001, 40002, 50002}
  type Found struct {
      Port         int
      Info         Info
      LoopbackOnly bool
  }
  func DetectLocal(ctx context.Context) []Found // never nil-vs-empty sensitive: callers only range over it
  ```
  A refused or unreachable connection returns the net error wrapped (not `ErrNotTCI`). A deadline hit before any `protocol` command returns `ErrNotTCI` when the TCP connection had been made.

- [ ] **Step 1: Test helper `faketci_test.go`.** `startFake(t, behaviour) (port int)`: a listener on `127.0.0.1:0`, closed by `t.Cleanup`, hand-written with `net` (read the request up to the blank line, answer `101` with a correct `Sec-WebSocket-Accept`, then send unmasked text frames). Behaviours: `greeting(msgs ...string)` (one text frame per message, then keep the connection open), `httpPage` (answers `200 OK` with HTML), `silent` (accepts, sends nothing), `bigFrame` (a text frame header that declares 2 MiB), `closeAfterHandshake`. The helper records every byte the client sent after the handshake so a test can assert on it.
- [ ] **Step 2: Failing tests `probe_test.go`:**
  ```go
  // TestProbeSmartSDRGreeting: the measured SmartSDR greeting
  greeting("protocol:CommonRadio,2.1;", "device:FLEX-6700;", "receive_only:false;")
  // want Info{Protocol:"CommonRadio", Version:"2.1", Device:"FLEX-6700"}
  // TestProbeOneFrameManyCommands
  greeting("PROTOCOL:ExpertSDR3,1.9;device:SunSDR2DX;ready;")
  // want Info{"ExpertSDR3","1.9","SunSDR2DX"}
  // TestProbeNoDeviceIsStillTCI
  greeting("protocol:ExpertSDR3,1.9;", "ready;")   // want Device == "", err == nil
  // TestProbeStopsAtReady: greeting("protocol:X,1;","ready;") returns in under 1 s
  // TestProbeHTTPPageIsNotTCI, TestProbeBigFrameIsNotTCI, TestProbeCloseAfterHandshakeIsNotTCI: errors.Is(err, ErrNotTCI)
  // TestProbeSilentServerTimesOut: errors.Is(err, ErrNotTCI) and elapsed < 3500 ms
  // TestProbeRefused: a port nobody listens on: err != nil and !errors.Is(err, ErrNotTCI)
  // TestProbeSendsNoTCICommand: after a successful probe, what the fake recorded after the
  //   handshake is nothing or exactly one masked close frame (opcode 8)
  // TestProbeHonoursContext: ctx cancelled after 100 ms against the silent fake returns in under 1 s
  ```
- [ ] **Step 3:** Run `go test ./internal/tciprobe/` and see it fail to compile.
- [ ] **Step 4:** Implement `probe.go` by hand over `net.Conn` (no WebSocket library): the timings and the stop conditions of spec §4; frame reader for opcodes text (1), continuation (0), binary (2, skipped), close (8), ping (9, ignored), pong (10, ignored), with 7-bit, 16-bit and 64-bit lengths and a 1 MiB cap; a command split on `;` that keeps a partial command across frames.
- [ ] **Step 5:** Run the probe tests and see them pass.
- [ ] **Step 6: Failing tests `detect_test.go`** against an unexported `detect(ctx, ports []int, lanAddr func() (netip.Addr, bool)) []Found` that `DetectLocal` calls with `CandidatePorts` and the real address lookup:
  - `TestDetectFindsInGivenOrder`: two fakes on ports p1 and p2, `detect(ctx, []int{p2, p1, free}, none)` returns two entries, ports `[p2, p1]`.
  - `TestDetectSkipsNonTCI`: an `httpPage` fake and a `silent` fake give an empty result, in under 3.5 s.
  - `TestDetectLoopbackOnly`: a fake bound to `127.0.0.1`, `lanAddr` returning `127.0.0.2` → `LoopbackOnly == true`.
  - `TestDetectNotLoopbackOnlyWhenLANAnswers`: `lanAddr` returning `127.0.0.1` → `false`.
  - `TestDetectNoLANAddress`: `lanAddr` returning `ok == false` → `false`.
- [ ] **Step 7:** Implement `detect.go` (ports probed concurrently, 1.5 s each; the loopback-only check of spec §4 with a 500 ms dial), see the tests pass.
- [ ] **Step 8:** Manual check, recorded in the report: a throwaway `go run` program that prints `DetectLocal` against this machine. SmartSDR's TCI server is on `*:40001` here; expected `{40001 {CommonRadio 2.1 FLEX-6700} false}`. If SmartSDR is not running, say so in the report and go on.
- [ ] **Step 9:** `go vet ./... && go test ./...` clean. Commit: `Add TCI probe and local detection`.

---

### Task 3: Go announce manager and built-in responder backend

**Files:**
- Create: `internal/announce/announce.go` (types), `internal/announce/manager.go`, `internal/announce/manager_test.go`, `internal/announce/builtin.go`, `internal/announce/builtin_test.go`, `internal/announce/builtin_mdns_test.go`, `internal/announce/avahi_other.go`

**Interfaces:**
- Consumes: `target.Target`, `target.Classify`, `target.ProxyLabel`, `target.ShortHostname`; `config.Announcement`.
- Produces:
  ```go
  const ServiceType = "_tci._tcp"
  type Service struct {
      Instance string
      Port     int
      Target   target.Target
  }
  // State is what a backend reports, possibly many times, about one publication.
  type State struct {
      Announced  bool
      Instance   string // the name really announced (may differ after a collision)
      HostTarget string // SRV target without the trailing dot, e.g. "mac.local"
      Err        error  // not nil: not announced right now, and why
  }
  type Publication interface{ Close() error }
  type Backend interface {
      Name() string // "builtin" | "avahi"
      // Publish returns at once. onState is called from another goroutine, never from inside Publish.
      Publish(svc Service, onState func(State)) (Publication, error)
      Close() error
  }
  var ErrUnavailable = errors.New("backend not available on this system")
  func NewBuiltin() Backend
  func NewAvahi() (Backend, error)         // this task: avahi_other.go, build tag !linux, returns ErrUnavailable. Task 4 adds the linux file.
  func Select(pref string) (Backend, error) // "auto": NewAvahi, else NewBuiltin. "avahi": NewAvahi or its error. "builtin". Anything else: error.

  type Status struct {
      State         string `json:"state"` // "disabled" | "starting" | "announcing" | "error"
      AnnouncedName string `json:"announcedName,omitempty"`
      Target        string `json:"target,omitempty"` // "<HostTarget>:<port>"
      Error         string `json:"error,omitempty"`
  }
  func NewManager(b Backend) *Manager
  func (m *Manager) Apply(list []config.Announcement) // reconcile to this list
  func (m *Manager) Status(id string) Status          // unknown id: {State:"disabled"}
  func (m *Manager) Close() error                     // closes every publication, then the backend
  ```
  A linux build needs `NewAvahi` before Task 4 lands: this task writes `avahi_other.go` (build tag `!linux`) and a temporary stub `avahi_linux.go` (build tag `linux`), both returning `ErrUnavailable`. Task 4 replaces the stub. Add `internal/announce/avahi_linux.go` to this task's files.

- [ ] **Step 1: Failing tests `manager_test.go`** with a `fakeBackend` that records `Publish` calls and closes, and lets the test fire `onState`:
  - `TestApplyPublishesEnabledOnly`: two entries, one disabled → one `Publish` with `Service{Instance:"A", Port:40001, Target: Local}`; statuses `"starting"` and `"disabled"`.
  - `TestStatusFollowsState`: firing `State{Announced:true, Instance:"A (2)", HostTarget:"mac.local"}` gives `Status{State:"announcing", AnnouncedName:"A (2)", Target:"mac.local:40001"}`; firing `State{Err: errors.New("boom")}` gives `{State:"error", Error:"boom"}`.
  - `TestApplyUnchangedDoesNotRepublish`: the same list applied twice → one `Publish`, zero closes.
  - `TestApplyChangeRepublishes`: port changed → old publication closed, second `Publish`. Same for name and for host.
  - `TestApplyRemovedAndDisabledClose`: an entry removed from the list, and an entry switched to disabled, are each closed; status `"disabled"`.
  - `TestPublishErrorIsStatus`: `Publish` returning an error gives `{State:"error"}` with that text, and the next `Apply` of the same list tries again.
  - `TestBadHostIsStatusNotPanic`: `Host:"bad host"` gives `{State:"error"}`; no `Publish`.
  - `TestLateStateAfterCloseIsIgnored`: `onState` fired after the entry was removed does not bring its status back.
  - `TestClose`: closes every publication and the backend, once each.
  - `TestSelect`: `"builtin"` → name `"builtin"`; `"nonsense"` → error.
  Run with `-race`.
- [ ] **Step 2:** See it fail, implement `announce.go` and `manager.go`, see `go test -race ./internal/announce/` pass.
- [ ] **Step 3: Failing tests `builtin_test.go`** for the backend built with an unexported constructor `newBuiltin(d builtinDeps) *builtin` whose deps are the seams:
  ```go
  type shutdowner interface{ Shutdown() }
  type builtinDeps struct {
      register      func(instance string, port int) (shutdowner, error)                       // zeroconf.Register
      registerProxy func(instance string, port int, hostLabel string, ip netip.Addr) (shutdowner, error) // zeroconf.RegisterProxy
      resolve       func(ctx context.Context, host string) ([]netip.Addr, error)
      ifaceSig      func() string  // a string that changes when the interface addresses change
      hostname      func() string  // os.Hostname
  }
  func (b *builtin) tick() // one 10 s step: interface check, and the 15 s / 60 s resolve timers. NewBuiltin runs it from a ticker.
  ```
  `tick()` takes its notion of elapsed time from the count of ticks (10 s each), so tests advance time by calling it.
  - `TestLocalRegisters`: `register("A", 40001)` called once; state `{Announced:true, Instance:"A", HostTarget:"mac.local"}` with `hostname` returning `"Mac.lan"` (short name, lower-cased, plus `.local`).
  - `TestIPRegistersProxy`: `registerProxy("A", 40001, "tci-192-168-1-50", 192.168.1.50)`; `HostTarget == "tci-192-168-1-50.local"`.
  - `TestHostnameResolvesToProxy`: `resolve` gives `[2001:db8::1, 192.168.1.60]` → proxy with `192.168.1.60` (first IPv4 wins; IPv6 only when there is no IPv4).
  - `TestHostnameUnresolvedRetries`: `resolve` fails → state `Err` whose text contains the host name; nothing registered; after 2 ticks (20 s ≥ 15 s) with `resolve` now working → registered, `Announced`.
  - `TestHostnameReResolveOnChange`: after 6 ticks with a new address → old registration shut down, new one registered with the new label; with the same address → no re-registration.
  - `TestInterfaceChangeReRegistersAll`: two publications, `ifaceSig` changes, one tick → both shut down and registered again; no change → nothing.
  - `TestRegisterErrorIsState`: `register` returning an error → state `Err`; a later interface change retries it.
  - `TestCloseShutsDown`: closing a publication shuts its registration down; `tick` after that does nothing for it; backend `Close` shuts the rest and stops the ticker goroutine (the test checks with a `done` channel the backend exposes to the test file).
  Run with `-race`.
- [ ] **Step 4:** See it fail, then `go get github.com/libp2p/zeroconf/v2@latest` and upgrade `golang.org/x/net`, `golang.org/x/sys`, `github.com/miekg/dns` to latest (the versions zeroconf pins do not link with current Go: `invalid reference to syscall.recvmsg`). Implement `builtin.go`: real deps are `zeroconf.Register(instance, "_tci._tcp", "local.", port, nil, nil)` and `zeroconf.RegisterProxy(instance, "_tci._tcp", "local.", port, hostLabel, []string{ip.String()}, nil, nil)`, each followed by `server.TTL(120)`; `resolve` is `net.DefaultResolver.LookupNetIP(ctx, "ip", host)` under a 5 s timeout; `ifaceSig` is the sorted `net.InterfaceAddrs()` strings joined. `onState` is always called from a goroutine other than the caller of `Publish`. See the tests pass.
- [ ] **Step 5: `builtin_mdns_test.go`** (skipped unless `TCIA_MDNS_TEST=1`): `TestBuiltinOnTheWire` publishes `Service{Instance: "tcia-test-<random hex>", Port: 40001, Target: ip 192.0.2.10}` with `NewBuiltin()`, browses `_tci._tcp` with `zeroconf.Browse` for up to 5 s, and requires an entry with that instance, port 40001, host name `tci-192-0-2-10.local.` and IPv4 `192.0.2.10`; closes; passes.
- [ ] **Step 6:** Run `TCIA_MDNS_TEST=1 go test -race ./internal/announce/`. Then a manual check against the system's Bonjour, recorded in the report: a throwaway `go run` program publishes a local and an IP service for 20 s while `dns-sd -B _tci._tcp local.`, `dns-sd -L "<instance>" _tci._tcp local.` and `dns-sd -G v4 tci-192-0-2-10.local` run (each in the background for 5 s, then killed by its own pid). Expected: both instances listed; the IP one "can be reached at tci-192-0-2-10.local.:40001"; the address `192.0.2.10`.
- [ ] **Step 7:** `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...`, the same for `linux/arm` with `GOARM=6` and for `linux/arm64`; `go vet ./... && go test -race ./...` clean. Commit: `Add announce manager and built-in mDNS backend`.

---

### Task 4: Avahi backend (Linux) and its Docker test

**Files:**
- Create: `internal/announce/avahi.go` (logic, no build tag, no D-Bus import), `internal/announce/avahi_test.go`, `scripts/test-avahi-docker.sh`
- Replace: `internal/announce/avahi_linux.go` (Task 3's stub becomes the real D-Bus connection and `NewAvahi`)

**Interfaces:**
- Consumes: Task 3's `Backend`, `Publication`, `Service`, `State`, `ErrUnavailable`, `ServiceType`; `target.ProxyLabel`.
- Produces: `NewAvahi() (Backend, error)` on Linux: connects to the system bus, calls `org.freedesktop.Avahi.Server.GetVersionString` on object `/`; any failure → an error that wraps `ErrUnavailable`. Backend name `"avahi"`.
- The logic in `avahi.go` talks to the daemon only through this interface, so it is tested with a fake and compiles on every OS:
  ```go
  type avahiConn interface {
      HostNameFqdn() (string, error)
      AlternativeServiceName(name string) (string, error)
      NewGroup() (avahiGroup, error)
      // Events delivers daemon-level events: daemonUp (the bus name got an owner) and daemonDown.
      Events() <-chan avahiEvent
      Close() error
  }
  type avahiGroup interface {
      AddService(name, host string, port uint16) error // type _tci._tcp, domain "", no TXT, interface -1, protocol -1, flags 0
      AddAddress(name string, ip netip.Addr) error     // interface -1, protocol -1, flags 16 (no reverse)
      Commit() error
      Reset() error
      Free() error
      States() <-chan avahiGroupState // registering=1, established=2, collision=3, failure=4 (+ error text)
  }
  var errAvahiCollision = errors.New("name collision") // AddService returns this for org.freedesktop.Avahi.CollisionError
  func newAvahiBackend(c avahiConn) Backend
  ```

- [ ] **Step 1: Failing tests `avahi_test.go`** with a fake `avahiConn` / `avahiGroup` that records calls and lets the test send states and events:
  - `TestAvahiLocal`: `AddService("A", "", 40001)` then `Commit`; on `established` → `State{Announced:true, Instance:"A", HostTarget:"pi.local"}` (`HostNameFqdn` returns `"pi.local"`).
  - `TestAvahiIP`: a group with `AddAddress("tci-192-168-1-50.local", 192.168.1.50)` committed, and a service group with `AddService("A", "tci-192-168-1-50.local", 40001)`.
  - `TestAvahiHostname`: `AddService("A", "radio.example.com", 40001)`; no `AddAddress` at all.
  - `TestAvahiSharedAddress` (Review Focus 1): two publications on `192.168.1.50` → exactly one `AddAddress`; closing the first frees its service group and not the address group; closing the second frees the address group.
  - `TestAvahiCollisionByState` (Review Focus 3): state `collision` → `Reset`, `AlternativeServiceName("A")` → `"A #2"`, `AddService("A #2", …)`, `Commit`; then `established` → `State.Instance == "A #2"`.
  - `TestAvahiCollisionByError`: `AddService` returning `errAvahiCollision` takes the same path.
  - `TestAvahiCollisionGivesUp`: 10 collisions in a row → `State.Err` not nil, text contains `name`.
  - `TestAvahiFailureState`: state `failure` with text `"x"` → `State.Err` contains `"x"`.
  - `TestAvahiDaemonRestart` (Review Focus 4): `daemonDown` → every publication reports `Err` whose text contains `avahi-daemon`; `daemonUp` → new groups are made and every service (and shared address) is added again; `established` → `Announced`.
  - `TestAvahiClose`: frees every group, closes the connection, and no goroutine is left (checked through a `done` channel the backend exposes to the test file).
  Run with `-race`.
- [ ] **Step 2:** See it fail, implement `avahi.go`, see it pass on this machine (macOS: the logic has no build tag).
- [ ] **Step 3:** `go get github.com/godbus/dbus/v5@latest`. Write `avahi_linux.go`: the real `avahiConn` over the system bus. Destination `org.freedesktop.Avahi`; server interface `org.freedesktop.Avahi.Server` on `/` (`EntryGroupNew`, `GetHostNameFqdn`, `GetAlternativeServiceName`, `GetVersionString`); group interface `org.freedesktop.Avahi.EntryGroup` (`AddService(iiussssqaay)`, `AddAddress(iiuss)`, `Commit`, `Reset`, `Free`, signal `StateChanged(is)`); daemon events from `org.freedesktop.DBus` `NameOwnerChanged` for `org.freedesktop.Avahi`. Subscribe to a group's `StateChanged` before `Commit`. The file has no logic beyond the mapping.
- [ ] **Step 4:** `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./... && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build ./... && GOOS=linux go vet ./internal/announce/`.
- [ ] **Step 5: `scripts/test-avahi-docker.sh`** (bash, `set -euo pipefail`, run from the repo root, needs `docker`). It: cross-builds a small test driver for the container's architecture (`go build -o <tmp>/avahi-driver ./internal/announce/avahitest`, a `package main` you add under `internal/announce/avahitest/main.go` that calls `announce.Select("avahi")`, publishes the services named on its command line as `name=host:port` arguments, prints one line per state change as `STATE <name> announced=<bool> instance=<q> target=<q> err=<q>`, and withdraws on SIGTERM); starts `debian:bookworm-slim`, installs `dbus avahi-daemon avahi-utils`, starts `dbus-daemon --system` and `avahi-daemon --no-chroot -D`; runs the driver with
  `local=localhost:40001  ip=192.0.2.10:40001  ip2=192.0.2.10:40002  host=radio.example.com:40001`;
  then asserts, printing `ok` / `FAIL` per line and exiting non-zero on any failure:
  1. `avahi-browse -ptr _tci._tcp` has a resolved (`=`) line for `local` with port 40001 and the container's host name; for `ip` with host `tci-192-0-2-10.local`, address `192.0.2.10`, port 40001; for `ip2` the same host and port 40002.
  2. `avahi-browse -pt _tci._tcp` lists `host`; `avahi-resolve -n tci-192-0-2-10.local` gives `192.0.2.10`.
  3. A second driver started with `local=localhost:40001` (same name) reports `instance="local #2"`, and stops.
  4. `avahi-daemon` killed and started again: within 10 s `avahi-browse -pt _tci._tcp` lists all four again.
  5. After SIGTERM to the driver, `avahi-browse -pt _tci._tcp` lists none of them.
  The container is removed on every exit path (`trap`).
- [ ] **Step 6:** Run `scripts/test-avahi-docker.sh`. Every line `ok`. Paste its output into the report. If Docker cannot run here, report BLOCKED with the error; do not mark the task done on unit tests alone.
- [ ] **Step 7:** `go vet ./... && go test -race ./...` clean. Commit: `Add Avahi backend with Docker integration test`.

---

### Task 5: Go web API and the program's main

**Files:**
- Create: `internal/web/server.go`, `internal/web/server_test.go`, `internal/web/static/index.html` (a placeholder page; Task 6 writes the real one), `cmd/tci-announcer/main.go`, `cmd/tci-announcer/main_test.go`, `cmd/tci-announcer/browser.go`

**Interfaces:**
- Consumes: `config.Store` and its errors; `announce.Manager`, `announce.Status`, `announce.Select`; `tciprobe.Probe`, `tciprobe.DetectLocal`, `tciprobe.Found`, `tciprobe.Info`; `target.Classify`, `target.SuggestName`, `target.ShortHostname`, `target.ValidatePort`.
- Produces:
  ```go
  type Options struct {
      Version      string
      Backend      string // announce backend name, for display
      Hostname     string // os.Hostname()
      LoopbackOnly bool   // the listener is bound to loopback only: enforce the Host check
      // Seams for tests; nil means the real ones.
      Detect func(ctx context.Context) []tciprobe.Found
      Probe  func(ctx context.Context, host string, port int) (tciprobe.Info, error)
  }
  func New(store *config.Store, mgr *announce.Manager, opt Options) *Server
  func (s *Server) Handler() http.Handler
  ```
  The API is the table in spec §5.1, with exactly those JSON field names. Static files are embedded with `//go:embed static` and served at `/`.

- [ ] **Step 1: Failing tests `server_test.go`** (`httptest`, a real `config.Store` in `t.TempDir()`, a `Manager` over a fake backend, fake `Detect` / `Probe`):
  - `TestStateEmpty`: `GET /api/state` → 200, `{"version":"test","backend":"fake","hostname":"Mac.local","announcements":[]}` (an empty array, not `null`).
  - `TestCreateListUpdateDelete`: `POST` `{"name":"A","host":"192.168.1.50","port":40001,"enabled":true}` → 201 with an `id`; the fake backend saw one `Publish`; `GET /api/state` lists it with `status.state` `"starting"`; `PUT` with `"enabled":false` → 200 and the publication closed; `DELETE` → 204; `DELETE` again → 404.
  - `TestValidationErrors`: `POST` with `"host":"bad host"` → 400 `{"error":…,"field":"host"}`; `"port":0` → `field` `"port"`; malformed JSON → 400; unknown id on `PUT` → 404.
  - `TestDetect`: fake `Detect` returns `{40001, {CommonRadio 2.1 FLEX-6700}, true}` → `{"found":[{"port":40001,"device":"FLEX-6700","protocol":"CommonRadio","version":"2.1","loopbackOnly":true,"suggestedName":"FLEX-6700 on Mac","alreadyAnnounced":false}]}`; after a local announcement on port 40001 is added, `alreadyAnnounced` is `true`; a `192.168.1.50:40001` announcement does not count.
  - `TestProbe`: `POST /api/probe` `{"host":"192.168.1.50","port":40001}` with the fake answering → `{"ok":true,"device":"FLEX-6700","protocol":"CommonRadio","version":"2.1","suggestedName":"FLEX-6700 at 192.168.1.50"}`; the fake saw host `192.168.1.50`. `{"host":"","port":40001}` probes `127.0.0.1`. A probe error → 200 `{"ok":false,"error":…}` whose text is `tciprobe.ErrNotTCI`'s for that error, and for other errors says the server did not answer at `host:port`. A bad host → 400 with `field`.
  - `TestSecurity`: `POST` without `Content-Type: application/json` → 415; `Origin: http://evil.example` with `Host: 127.0.0.1:8737` → 403; `Origin: http://127.0.0.1:8737` → allowed; with `LoopbackOnly` a request whose `Host` is `evil.example:8737` → 403, and `localhost:8737`, `127.0.0.1:8737`, `[::1]:8737` pass; without `LoopbackOnly` the `Host` `pi.local:8737` passes; a 70 KiB body → 413 or 400, and nothing is stored.
  - `TestIndexServed`: `GET /` → 200, `Content-Type` starts with `text/html`.
  - `TestUnknownAPIPath`: `GET /api/nope` → 404 with a JSON body.
- [ ] **Step 2:** See it fail, implement `server.go` with `http.ServeMux` method patterns (`"GET /api/state"`, `"PUT /api/announcements/{id}"`, …). After every successful mutation call `mgr.Apply(store.Get().Announcements)`. Probe and detect run under a 5 s context. See it pass with `-race`.
- [ ] **Step 3: Failing test `main_test.go`** for `run(ctx context.Context, args []string, stdout, stderr io.Writer) int` (the whole program; `main` only calls it with a signal context and `os.Exit`s):
  - `TestVersionFlag`: `--version` prints `tci-announcer <version>` and returns 0.
  - `TestBadFlag`: returns 2.
  - `TestCorruptConfigStops`: a config file holding `{not json` → returns 1, stderr names the file, the file is unchanged.
  - `TestServesAndStops`: `--listen 127.0.0.1:0 --no-browser --backend builtin --config <tmp>` in a goroutine; the test reads the URL from the stdout line `TCI Announcer is running. Open http://127.0.0.1:<port>/`, gets `/api/state` (200), cancels the context, and `run` returns 0 within 3 s.
  - `TestListenInUse`: a port already bound → returns 1, stderr contains `already in use` and the address.
- [ ] **Step 4:** Implement `main.go` and `browser.go` per spec §5.1: flags `--listen` (default `127.0.0.1:8737`), `--config`, `--backend` (default `auto`), `--no-browser`, `--version`; `var version = "dev"` (set with `-ldflags -X main.version=…`). `LoopbackOnly` is true when the listen host is a loopback IP or `localhost`. The URL printed for a wildcard listen address uses the machine's host name. `openBrowser(url)`: `open` on darwin, `rundll32 url.dll,FileProtocolHandler` on windows, `xdg-open` on linux only when `DISPLAY` or `WAYLAND_DISPLAY` is set; a failure is logged and ignored. On context end: `http.Server.Shutdown` (2 s), then `Manager.Close`.
- [ ] **Step 5:** Tests pass with `-race`. Manual check, recorded in the report: `go run ./cmd/tci-announcer --no-browser --listen 127.0.0.1:18737 --config <scratch>/c.json` in the background (by pid); `curl` the API to add `{"name":"tcia-manual","host":"192.0.2.20","port":40001,"enabled":true}`; `dns-sd -B _tci._tcp local.` (5 s) lists `tcia-manual`; `GET /api/state` shows `"announcing"` and target `tci-192-0-2-20.local:40001`; `GET /api/detect` shows SmartSDR when it is running; send SIGINT; `dns-sd -B` (5 s) no longer lists it (a `Rmv` line appears); the process is gone.
- [ ] **Step 6:** Cross-builds of Global Constraints pass; `go vet ./... && go test -race ./...` clean. Commit: `Add web API and tci-announcer command`.

---

### Task 6: The web UI page

**Files:**
- Replace: `internal/web/static/index.html`
- Create: `internal/web/static/app.js`, `internal/web/static/style.css`, `internal/web/static_test.go`

**Interfaces:**
- Consumes: the HTTP API of spec §5.1 exactly as Task 5 serves it.
- Produces: element ids a test and a person's bookmarklet can rely on: `#announcements` (the list), `#add-form`, `#f-name`, `#f-host`, `#f-port`, `#f-test`, `#f-save`, `#detected-note`, `#form-error`.

What the page is: one screen, no framework, no build step, no network requests except to its own origin (works on a LAN with no internet). Use the frontend-design skill if you have it.

- A header: `TCI Announcer`, and under it one quiet line: the machine's host name and the backend (`Announcing from Mac.local · built-in mDNS`).
- **The list** of announcements. Each row: the name; `host:port` as typed; a status: `Announcing as "<announcedName>" → <target>` (the name part only when it differs from the entry's name), `Starting…`, `Off`, or the error text; an on/off switch; `Edit`; `Delete` (asks once: `Stop announcing "<name>" and remove it?`). An empty list says: `Nothing is announced yet. Add a TCI server below.`
- **The form** (add, and the same form for edit): Name, Host (placeholder `localhost, 192.168.1.50 or radio.local`; a hint under it: `Leave empty or type localhost for a TCI server on this computer.`), Port (default `40001`), a `Test` button and a primary button `Announce` (`Save` when editing, with `Cancel`).
  - On load, `GET /api/detect`. The first entry with `alreadyAnnounced == false` prefills the empty form (host `localhost`, its port, its `suggestedName`), and `#detected-note` says `Found <device> on this computer (TCI on port <port>).` With `loopbackOnly` it adds, as a warning: `It only listens on this computer's loopback address, so other programs cannot reach it through the announcement. Allow network connections in the TCI program.` Nothing found: the note is hidden and the form is empty with port 40001. A field the user has typed in is never overwritten by a prefill.
  - `Test` posts `/api/probe` and shows `TCI server found: <device> (<protocol> <version>)` or the error; when the Name field is empty it takes `suggestedName`.
  - A 400 puts the message in `#form-error` and focuses the field named by `field`.
- State refresh: `GET /api/state` every 3 s and after every change; a refresh never rebuilds a row the user is interacting with and never touches the form. When the server stops answering, a line says `The announcer is not running.` and the page keeps trying.
- Light and dark by `prefers-color-scheme`. Usable at 360 px wide (a phone opening a Pi's page). Every control has a label; the switch is a real checkbox; visible focus; status text is never colour alone.
- All text set with `textContent` (a server name or error is data, never HTML).

- [ ] **Step 1: Failing test `static_test.go`:** `GET /` contains each id listed under Produces; `GET /app.js` and `GET /style.css` are 200 with JavaScript and CSS content types; the three files together contain no `http://` or `https://` URL (no external asset) and `app.js` contains no `innerHTML`.
- [ ] **Step 2:** Write the three files. See the test pass.
- [ ] **Step 3: Exercise it in a real browser** (the Playwright browser tools, or `open` and report what you could not automate). Start the program as in Task 5 Step 5 on `127.0.0.1:18737` with a scratch config. Check and record in the report, with one screenshot each at 1280 px and 390 px wide, light and dark:
  1. First load with SmartSDR running: the form is prefilled (`FLEX-6700 on <machine>`, `localhost`, `40001`) and the note shows. Without SmartSDR: empty form.
  2. `Announce` adds the row; within 3 s the status says `Announcing … → <machine>.local:40001`; `dns-sd -B _tci._tcp local.` lists it.
  3. Add `192.0.2.30` port `40001` with `Test`: an error line, the entry can still be saved; its status shows the proxy target.
  4. Host `bad host` → the message appears in `#form-error`, focus is in the Host field, nothing is added.
  5. Switch off, switch on, edit the name, delete (with the confirmation): each shows in the list within 3 s and in `dns-sd -B`.
  6. Stop the program: the "not running" line appears; start it again: the list comes back.
  7. Keyboard only: every control reachable and operable; focus visible.
  Stop the program (by pid) when done.
- [ ] **Step 4:** `go vet ./... && go test -race ./...` clean. Commit: `Add web UI`.

---

### Task 7: Swift package core: target rules, store, TCI probe, detection

**Files:**
- Create: `apple/AnnouncerCore/Package.swift`, `apple/AnnouncerCore/Sources/AnnouncerCore/Target.swift`, `…/Announcement.swift`, `…/TCIProbe.swift`, `…/LocalDetection.swift`, `apple/AnnouncerCore/Tests/AnnouncerCoreTests/TargetTests.swift`, `…/AnnouncementStoreTests.swift`, `…/FakeTCIServer.swift`, `…/TCIProbeTests.swift`, `…/LocalDetectionTests.swift`

**Interfaces:**
- Consumes: nothing. Mirrors the Go behaviour of Tasks 1 and 2 by following spec §3 and §4, not by reading the Go code.
- Produces (all `public`):
  ```swift
  public struct IPAddress: Equatable, Hashable, Sendable {
      public let text: String      // canonical: "192.168.1.50", "2001:db8::10"
      public let bytes: [UInt8]    // 4 or 16
      public var isIPv6: Bool { get }
      public var proxyLabel: String { get }   // "tci-192-168-1-50"
  }
  public enum AnnounceTarget: Equatable, Sendable { case local, ip(IPAddress), hostname(String) }
  public struct TargetError: Error, Equatable, LocalizedError { public let message: String }
  public func classifyHost(_ host: String) throws -> AnnounceTarget
  public func validatePort(_ port: Int) throws
  public func normalizeInstanceName(_ name: String) throws -> String
  public func suggestName(device: String, target: AnnounceTarget, machine: String) -> String
  public func shortHostname(_ h: String) -> String

  public struct Announcement: Codable, Identifiable, Equatable, Sendable {
      public var id: String; public var name: String; public var host: String
      public var port: Int; public var enabled: Bool
  }
  public struct ValidationError: Error, Equatable, LocalizedError {
      public enum Field: Sendable { case name, host, port, none }
      public let field: Field; public let message: String
  }
  public let maxAnnouncements = 16
  /// Returns the entry as it is stored (trimmed name, host "" → "localhost", a new 8-hex id when `draft.id` is empty).
  public func validated(_ draft: Announcement, among existing: [Announcement]) throws -> Announcement
  public final class AnnouncementStore {
      public static let defaultsKey = "announcements.v1"
      public init(defaults: UserDefaults = .standard)
      public func load() -> [Announcement]      // missing or unreadable value: []
      public func save(_ list: [Announcement])  // a JSON string under defaultsKey
  }

  public struct TCIInfo: Equatable, Sendable { public var protocolName: String; public var version: String; public var device: String }
  public enum TCIProbeError: Error, Equatable, LocalizedError { case notTCI, unreachable(String) }
  public func probeTCI(host: String, port: Int, timeout: TimeInterval = 3) async throws -> TCIInfo
  public struct FoundServer: Equatable, Sendable { public var port: Int; public var info: TCIInfo; public var loopbackOnly: Bool }
  public let candidatePorts = [40001, 50001, 40002, 50002]
  public func detectLocalTCI() async -> [FoundServer]
  /// Pure parser, fed each text message; `isDone` when protocol and device are known or `ready` was seen.
  public struct TCIGreetingParser { public init(); public mutating func feed(_ text: String); public var info: TCIInfo? { get }; public var isDone: Bool { get } }
  ```

- [ ] **Step 1:** `Package.swift`: swift-tools-version 5.9, `platforms: [.macOS(.v13), .iOS(.v16)]`, one library `AnnouncerCore`, one test target. No dependencies.
- [ ] **Step 2: Failing tests `TargetTests.swift`:** every row of the spec §3 vector table (`testClassifyVectors`, a table); `testErrorsSayWhy` (`host:40001` → message contains `port`; `fe80::1%en0` → `zone`; `192.168.1` → `IP address`); name, port, `suggestName` and `shortHostname` cases with the same values as Task 1's Go tests (`"FLEX-6700 on Mac"`, `"TCI on Mac"`, `"FLEX-6700"`, `"TCI at 192.168.1.50"`, `"FLEX-6700 at johns-ipad"`, the 63-byte truncation on a character boundary).
- [ ] **Step 3:** `swift test --package-path apple/AnnouncerCore` fails to compile. Implement `Target.swift` (`inet_pton` / `inet_ntop` for parsing and canonical text; IPv4-mapped IPv6 unmapped). Tests pass.
- [ ] **Step 4: Failing tests `AnnouncementStoreTests.swift`** (a `UserDefaults(suiteName:)` made and removed per test): round trip of two entries; the stored value is a `String` that parses as a JSON array; a garbage string loads as `[]`; `validated` trims the name, stores `""` host as `"localhost"`, assigns an id matching `^[0-9a-f]{8}$`, keeps an existing id, refuses a duplicate name without case (`field == .name`, message contains `already`) but lets an entry keep its own name, refuses bad host / port with the right `field`, refuses the 17th entry (message contains `16`).
- [ ] **Step 5:** Implement `Announcement.swift`. Tests pass.
- [ ] **Step 6: `FakeTCIServer.swift`** (test target): an `NWListener` on `127.0.0.1` port 0 with behaviours `greeting([String])`, `httpPage`, `silent`, `bigFrame`, `closeAfterHandshake` (raw TCP, hand-written handshake and frames, so it can misbehave), which records what the client sent after the handshake.
- [ ] **Step 7: Failing tests `TCIProbeTests.swift`:** the same cases as Task 2 Step 2 with the same values (`testSmartSDRGreeting` → `TCIInfo("CommonRadio","2.1","FLEX-6700")`, `testOneFrameManyCommands`, `testNoDeviceIsStillTCI`, `testStopsAtReady` under 1 s, `testHTTPPageIsNotTCI`, `testBigFrameIsNotTCI`, `testCloseAfterHandshakeIsNotTCI`, `testSilentServerTimesOut` → `.notTCI` in under 3.5 s, `testRefused` → `.unreachable`, `testSendsNoTCICommand`), plus `TCIGreetingParser` unit tests (a command split across two messages; upper-case command names; `ready` sets `isDone`).
- [ ] **Step 8:** Implement `TCIProbe.swift` with `NWConnection` and `NWProtocolWebSocket` (not `URLSession`). Every path cancels the connection and resumes the continuation exactly once. Tests pass.
- [ ] **Step 9: Failing tests `LocalDetectionTests.swift`** against an internal `detectLocalTCI(ports:lanAddress:)` that the public function calls: found in the given port order; non-TCI ports skipped; `loopbackOnly` true with `lanAddress` `127.0.0.2`, false with `127.0.0.1`, false with `nil`. Implement `LocalDetection.swift` (ports concurrently with a task group, 1.5 s each; first non-loopback IPv4 from `getifaddrs`; 500 ms TCP connect). Tests pass.
- [ ] **Step 10:** Manual check in the report: a `swift test` case run by hand, or a scratch `swift` script, printing `await detectLocalTCI()` on this machine; expected SmartSDR on 40001 when it is running.
- [ ] **Step 11:** `swift build --package-path apple/AnnouncerCore` and `swift test --package-path apple/AnnouncerCore` with no warnings. Commit: `Add AnnouncerCore Swift package: rules, store, probe`.

---

### Task 8: Swift package: dns_sd publisher and the app model

**Files:**
- Create: `apple/AnnouncerCore/Sources/AnnouncerCore/DNSSDPublisher.swift`, `…/AnnouncerModel.swift`, `apple/AnnouncerCore/Tests/AnnouncerCoreTests/DNSSDTestBrowser.swift`, `…/DNSSDPublisherTests.swift`, `…/AnnouncerModelTests.swift`

**Interfaces:**
- Consumes: Task 7's `AnnounceTarget`, `IPAddress`, `classifyHost`, `Announcement`, `validated(_:among:)`, `AnnouncementStore`, `ValidationError`, `TCIInfo`, `FoundServer`, `probeTCI`, `detectLocalTCI`, `suggestName`, `shortHostname`.
- Produces (all `public`):
  ```swift
  public struct ServiceSpec: Equatable, Sendable { public var instance: String; public var port: Int; public var target: AnnounceTarget }
  public enum PublishState: Equatable, Sendable {
      case starting
      case announced(name: String, hostTarget: String)   // hostTarget without the trailing dot
      case failed(String)
  }
  public protocol ServicePublishing: AnyObject {
      /// onState is called on the main queue, never from inside publish.
      func publish(_ spec: ServiceSpec, onState: @escaping (PublishState) -> Void) -> UUID
      func cancel(_ token: UUID)
      /// Drops every registration with the daemon and makes each again (iOS: after the app was suspended).
      func restartAll()
  }
  public final class DNSSDPublisher: ServicePublishing { public init() }

  public struct EntryStatus: Equatable, Sendable {
      public enum Kind: Sendable { case disabled, starting, announcing, error }
      public var kind: Kind; public var announcedName: String; public var target: String; public var error: String
  }
  public struct Draft: Equatable, Sendable { public var name: String; public var host: String; public var port: String }
  @MainActor public final class AnnouncerModel: ObservableObject {
      @Published public private(set) var announcements: [Announcement]
      @Published public private(set) var statuses: [String: EntryStatus]   // by Announcement.id
      @Published public private(set) var detected: [FoundServer]
      public init(store: AnnouncementStore, publisher: ServicePublishing, machineName: String,
                  detect: @escaping () async -> [FoundServer] = detectLocalTCI,
                  probe: @escaping (String, Int) async throws -> TCIInfo = { try await probeTCI(host: $0, port: $1) })
      public func start()                                   // publish every enabled entry
      public func add(_ draft: Draft) throws                // throws ValidationError
      public func update(id: String, _ draft: Draft) throws
      public func setEnabled(id: String, _ on: Bool)
      public func delete(id: String)
      public func status(for id: String) -> EntryStatus
      public func refreshDetection() async
      /// The first detected server with no local announcement on its port, as a ready-to-save draft; nil when none.
      public var prefill: (draft: Draft, found: FoundServer)? { get }
      public func test(_ draft: Draft) async -> Result<(info: TCIInfo, suggestedName: String), ValidationError>
      public func restartPublishing()                       // publisher.restartAll()
  }
  ```
  `EntryStatus.target` is `<hostTarget>:<port>`. `Draft.port` is the text of the field; not a number → `ValidationError(field: .port, …)`.

- [ ] **Step 1: `DNSSDTestBrowser.swift`** (test target): helpers over `dnssd` that a test awaits: `browse(type: "_tci._tcp", for seconds:) -> Set<String>` (instance names), `resolve(instance:) -> (hostTarget: String, port: Int)?`, `address(of host:) -> String?` (`DNSServiceGetAddrInfo`, IPv4). Each deallocates its `DNSServiceRef`.
- [ ] **Step 2: Failing tests `DNSSDPublisherTests.swift`** (each calls `try XCTSkipUnless(ProcessInfo.processInfo.environment["TCIA_MDNS_TEST"] == "1")`; instance names are `tcia-test-<random hex>`; every test cancels what it published):
  - `testLocal`: publish `.local` port 40001 → state `.announced(name: <instance>, hostTarget: h)` with `h` not empty; browse lists it; resolve gives port 40001.
  - `testIP`: publish `.ip(192.0.2.10)` → `hostTarget == "tci-192-0-2-10.local"`; resolve gives `tci-192-0-2-10.local.` port 40001; `address(of: "tci-192-0-2-10.local")` is `192.0.2.10`.
  - `testIPv6`: `.ip(2001:db8::10)` → resolve gives `tci-2001-db8--10.local.`.
  - `testHostname`: `.hostname("radio.example.com")` → resolve gives `radio.example.com.`.
  - `testSharedAddress` (Review Focus 1): two publications on `192.0.2.10`, ports 40001 and 40002 → both announced; cancel the first → the second still resolves and the address still answers; cancel the second → the address no longer answers within 3 s.
  - `testNameCollisionIsRenamed` (Review Focus 3): the same instance name published twice from two `DNSSDPublisher` objects with different ports → the second reports `.announced` with a name that differs from the first and begins with it.
  - `testCancelWithdraws`: after cancel, a fresh 2 s browse does not list the instance.
  - `testRestartAll`: after `restartAll()` each publication reports `.announced` again and browse lists it.
- [ ] **Step 3:** Implement `DNSSDPublisher.swift` with `import dnssd`: `DNSServiceRegister(&ref, 0, 0, name, "_tci._tcp", nil, host, port.bigEndian, 0, nil, callback, context)` where `host` is `nil` (local), `"<label>.local."` (ip) or `"<name>."` (hostname); the proxy record on one shared `DNSServiceCreateConnection` with `DNSServiceRegisterRecord(conn, &rec, kDNSServiceFlagsUnique, 0, "<label>.local", kDNSServiceType_A or _AAAA, kDNSServiceClass_IN, len, bytes, 120, callback, context)`, reference-counted per IP; `DNSServiceSetDispatchQueue` on a private serial queue; state delivered on the main queue; the local `hostTarget` is `ProcessInfo.processInfo.hostName` lower-cased with a trailing dot removed. A callback error (including `kDNSServiceErr_DefunctConnection` and `kDNSServiceErr_ServiceNotRunning`) becomes `.failed` with a sentence a person can read. Contexts passed to C are kept alive until their ref is deallocated; nothing is called back after `cancel`. Run `TCIA_MDNS_TEST=1 swift test --package-path apple/AnnouncerCore --filter DNSSDPublisherTests` and see it pass.
- [ ] **Step 4: Failing tests `AnnouncerModelTests.swift`** (`@MainActor`, a `FakePublisher: ServicePublishing` that records calls and lets the test fire states, a per-test `UserDefaults` suite):
  - `testStartPublishesEnabledOnly`; `testAddValidatesSavesAndPublishes` (the store holds it; one `publish` with `ServiceSpec("FLEX", 40001, .ip(192.168.1.50))`); `testAddBadPortText` (`Draft(port: "abc")` → `.port`); `testUpdateRepublishesOnlyOnChange`; `testSetEnabledOffCancels` (status `.disabled`); `testDeleteCancelsAndSaves`.
  - `testStatusFollowsState`: `.announced(name: "A (2)", hostTarget: "mac.local")` → `EntryStatus(kind: .announcing, announcedName: "A (2)", target: "mac.local:40001", error: "")`; `.failed("x")` → `kind .error`, `error "x"`.
  - `testLateStateAfterDeleteIsIgnored`.
  - `testPrefill`: `detect` returns `[FoundServer(port: 40001, info: ("CommonRadio","2.1","FLEX-6700"), loopbackOnly: false)]`, machine `"Mac"` → `prefill?.draft == Draft(name: "FLEX-6700 on Mac", host: "localhost", port: "40001")`; after a local announcement on 40001 exists → `nil`; an announcement of `192.168.1.50:40001` does not hide it.
  - `testTest`: a fake `probe` answering → `.success` with `suggestedName "FLEX-6700 at 192.168.1.50"`, probed host `192.168.1.50`; host `""` probes `127.0.0.1`; `.notTCI` → `.failure` whose message says it is not a TCI server; bad host → `.failure` with `field .host`.
  - `testRestartPublishing` calls `restartAll` once.
- [ ] **Step 5:** Implement `AnnouncerModel.swift`. All package tests pass, with and without `TCIA_MDNS_TEST=1`, no warnings. Commit: `Add dns_sd publisher and app model`.

---

### Task 9: The Apple app (macOS and iOS)

**Files:**
- Create: `apple/TCIAnnouncer.xcodeproj/project.pbxproj` (+ a shared scheme `TCIAnnouncer`), `apple/TCIAnnouncer/TCIAnnouncerApp.swift`, `apple/TCIAnnouncer/ContentView.swift`, `apple/TCIAnnouncer/AnnouncementRow.swift`, `apple/TCIAnnouncer/EditAnnouncementView.swift`, `apple/TCIAnnouncer/LaunchAtLogin.swift` (macOS), `apple/TCIAnnouncer/BackgroundKeepAlive.swift` (iOS), `apple/TCIAnnouncer/Info.plist`, `apple/TCIAnnouncer/TCIAnnouncer.entitlements`, `apple/TCIAnnouncer/Assets.xcassets/` (AppIcon, AccentColor), `scripts/make-app-icon.swift`

**Interfaces:**
- Consumes: Task 8's `AnnouncerModel`, `Draft`, `EntryStatus`, `DNSSDPublisher`, `AnnouncementStore`, `FoundServer`, `ValidationError`; Task 7's `shortHostname`.
- Produces: an Xcode project that builds one app target `TCIAnnouncer` for macOS and iOS from a clean clone with `xcodebuild`, no extra tool.

Project settings (exact): one target, `SUPPORTED_PLATFORMS = "iphoneos iphonesimulator macosx"`, `SDKROOT = auto`, `TARGETED_DEVICE_FAMILY = "1,2"`, `SUPPORTS_MACCATALYST = NO`, `IPHONEOS_DEPLOYMENT_TARGET = 16.0`, `MACOSX_DEPLOYMENT_TARGET = 13.0`, `PRODUCT_BUNDLE_IDENTIFIER = io.github.ac8l.TCIAnnouncer`, `PRODUCT_NAME = "TCI Announcer"`, `MARKETING_VERSION = 0.1.0`, `CURRENT_PROJECT_VERSION = 1`, `SWIFT_VERSION = 5.0`, `GENERATE_INFOPLIST_FILE = YES` with `INFOPLIST_FILE = TCIAnnouncer/Info.plist`, `CODE_SIGN_STYLE = Automatic`, `DEVELOPMENT_TEAM = ""`, `"CODE_SIGN_IDENTITY[sdk=macosx*]" = "-"`, `"CODE_SIGN_ENTITLEMENTS[sdk=macosx*]" = TCIAnnouncer/TCIAnnouncer.entitlements`, `ENABLE_HARDENED_RUNTIME = YES`, `LSApplicationCategoryType = public.app-category.utilities`. The package `AnnouncerCore` is a local package reference (`XCLocalSwiftPackageReference`, relative path `AnnouncerCore`). Write the `project.pbxproj` by hand with `objectVersion = 77` and a `PBXFileSystemSynchronizedRootGroup` for `TCIAnnouncer/` (so source files need no per-file entries). If after honest effort Xcode will not accept a hand-written project, generate it with XcodeGen run from a scratch directory (downloaded release binary, not installed system-wide), commit both `apple/project.yml` and the generated project, and say so in the report.

`Info.plist` keys: `NSBonjourServices` = [`_tci._tcp`], `NSLocalNetworkUsageDescription` = `TCI Announcer announces your TCI server on the local network and checks that it answers.`, `UIBackgroundModes` = [`audio`], `UILaunchScreen` = {} , `UISupportedInterfaceOrientations` all four for iPhone and iPad. Entitlements (macOS): `com.apple.security.app-sandbox`, `com.apple.security.network.client`, `com.apple.security.network.server`, all true.

The UI (same content and wording as the web UI of Task 6, native controls):

- A `NavigationStack` titled `TCI Announcer`. A list section of announcements: each row the name, `host:port`, the status line (`Announcing as "<announcedName>" → <target>` with the name part only when it differs; `Starting…`; `Off`; or the error), and a `Toggle`. Swipe / context menu `Delete` with the confirmation `Stop announcing "<name>" and remove it?`. Tap (iOS) or `Edit` (macOS) opens the edit sheet. Empty: `Nothing is announced yet. Add a TCI server.`
- A `+` toolbar button opens the same sheet for a new entry: Name, Host (prompt `localhost, 192.168.1.50 or radio.local`, footer `Leave empty or type localhost for a TCI server on this device.`), Port (default `40001`, number pad on iOS), `Test`, and `Announce` / `Save`. A new sheet opens prefilled from `model.prefill` with the line `Found <device> on this device (TCI on port <port>).` and, when `loopbackOnly`, the warning of Task 6 with "device" for "computer". A `ValidationError` shows under its field.
- When the list is empty and `prefill` is not nil, the main screen shows that found line with a button `Announce it`, which opens the prefilled sheet.
- `model.refreshDetection()` runs at launch and each time the app becomes active; `model.restartPublishing()` runs each time the app becomes active on iOS.
- macOS: `WindowGroup` plus `MenuBarExtra` (system image `antenna.radiowaves.left.and.right`) whose menu says `Announcing <n> TCI server(s)` or `Nothing announced`, then `Open TCI Announcer`, a `Launch at Login` toggle (`SMAppService.mainApp`; a failure shows the system's message), and `Quit`. Closing the window does not quit.
- iOS: a section `Background` with a toggle `Keep announcing in background` (stored in UserDefaults `keepAliveInBackground`, default off) and the footer `iOS stops announcing shortly after you leave the app. With this on, the app stays awake by playing silence, which uses some battery. It does not interrupt other audio.` `BackgroundKeepAlive` starts an `AVAudioSession` (`.playback`, options `.mixWithOthers`) and an `AVAudioEngine` playing a silent buffer on a loop while the switch is on and at least one announcement is enabled, and stops otherwise; it restarts after an audio interruption ends.
- The app icon: `scripts/make-app-icon.swift` draws it with CoreGraphics (an antenna with broadcast arcs on a flat rounded background, no text) and writes every size the asset catalog needs for macOS and the single 1024 px iOS icon; the generated PNGs are committed.

- [ ] **Step 1:** Write the project, the plist, the entitlements, a minimal `TCIAnnouncerApp.swift` showing `Text("TCI Announcer")`. `xcodebuild -project apple/TCIAnnouncer.xcodeproj -scheme TCIAnnouncer -destination 'platform=macOS' -derivedDataPath <scratch>/dd build` and the same with `-destination 'generic/platform=iOS Simulator'` both end in `BUILD SUCCEEDED`.
- [ ] **Step 2:** Write the views, the platform files, the icon script and assets. Both builds succeed with no warnings from the project's own code.
- [ ] **Step 3: Run the Mac app.** Launch the built app's executable with `-announcements.v1 '[{"id":"aaaaaaaa","name":"tcia-app-mac","host":"192.0.2.40","port":40001,"enabled":true}]'` in the background (by pid). `dns-sd -B _tci._tcp local.` (5 s) lists `tcia-app-mac`; `dns-sd -L tcia-app-mac _tci._tcp local.` (5 s) says `tci-192-0-2-40.local.:40001`. Take a screenshot of its window (`screencapture -l <window id>` or the whole screen if the window id cannot be had) and look at it: the row and its status read as specified. Quit it by pid; `dns-sd -B` no longer lists it.
- [ ] **Step 4: Run the iOS app in the Simulator.** Boot one available iPhone simulator, `xcrun simctl install`, `xcrun simctl launch <udid> io.github.ac8l.TCIAnnouncer -announcements.v1 '[{"id":"bbbbbbbb","name":"tcia-app-ios","host":"localhost","port":40001,"enabled":true}]'`; `dns-sd -B` on the Mac lists `tcia-app-ios`; `xcrun simctl io <udid> screenshot` and look at it. Then launch once with no arguments on a fresh install: with SmartSDR running on the Mac the main screen shows the found line (the Simulator shares the Mac's loopback); record what it shows. Terminate the app and shut the simulator down if you booted it.
- [ ] **Step 5:** Record in the report, plainly, what could not be checked here: a real iOS device, the background switch, the local-network permission prompt, Launch at Login.
- [ ] **Step 6:** `swift test --package-path apple/AnnouncerCore` still passes. Commit: `Add TCI Announcer app for macOS and iOS`.

---

### Task 10: Build, service unit, CI, README

**Files:**
- Create: `VERSION` (`0.1.0`), `Makefile`, `packaging/linux/tci-announcer.service`, `.github/workflows/ci.yml`, `README.md`

**Interfaces:**
- Consumes: the command of Task 5 (flags, the `main.version` variable), the scripts of Task 4, the Xcode project and package of Tasks 7 to 9.
- Produces: `make test`, `make build`, `make dist`, `make apple-test`, `make apple-build`.

- [ ] **Step 1: `Makefile`.** `VERSION := $(shell cat VERSION)`. `build`: `go build -o tci-announcer ./cmd/tci-announcer`. `test`: `go vet ./... && go test -race ./...`. `dist`: with `CGO_ENABLED=0`, `-trimpath`, `-ldflags "-s -w -X main.version=$(VERSION)"`, into `dist/`: `tci-announcer-windows-amd64.exe`, `tci-announcer-windows-arm64.exe`, `tci-announcer-linux-amd64`, `tci-announcer-linux-arm64`, `tci-announcer-linux-armv6` (`GOARCH=arm GOARM=6`: every Pi, Zero and 1 included), `tci-announcer-macos-arm64`, `tci-announcer-macos-amd64`. `apple-test`: `swift test --package-path apple/AnnouncerCore`. `apple-build`: the two `xcodebuild` lines of Task 9 Step 1 with `-derivedDataPath build/apple`. `clean`. Run `make test && make dist`; `file dist/*` shows the seven right formats; `dist/tci-announcer-macos-arm64 --version` prints `tci-announcer 0.1.0`.
- [ ] **Step 2: `packaging/linux/tci-announcer.service`.** `After=network-online.target avahi-daemon.service`, `Wants=network-online.target`; `ExecStart=/usr/local/bin/tci-announcer --no-browser --listen 0.0.0.0:8737 --config /var/lib/tci-announcer/config.json`; `DynamicUser=yes`, `StateDirectory=tci-announcer`, `Restart=on-failure`, `RestartSec=5`, `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`; `WantedBy=multi-user.target`. Check it in Docker, recorded in the report: in `debian:bookworm-slim`, `systemd-analyze verify` on the unit (with a stand-in executable at the `ExecStart` path) prints no error.
- [ ] **Step 3: `.github/workflows/ci.yml`.** On push and pull request. Job `go`: matrix `ubuntu-latest`, `windows-latest`, `macos-latest`; `actions/setup-go` with `go-version-file: go.mod`; `go vet ./...`; `go test -race ./...` (on Windows without `-race` if the runner lacks a C compiler: use `go test ./...` there). Job `dist` (ubuntu): `make dist`, upload `dist/` as an artifact. Job `avahi` (ubuntu): `scripts/test-avahi-docker.sh`. Job `apple` (macos-latest): `make apple-test` and the iOS Simulator build. No secrets, `permissions: contents: read`. Validate the YAML parses (`python3 -c 'import yaml,sys; yaml.safe_load(open(sys.argv[1]))' .github/workflows/ci.yml`, or `ruby -ryaml`). The report says the workflow has not run on GitHub.
- [ ] **Step 4: `README.md`**, for a radio amateur who wants RadioMail to find SmartSDR's TCI server, and after that for someone who wants to build it. Sections, in this order:
  1. What it is, in three sentences (the gap it fills; it only announces, it never carries TCI traffic).
  2. Which one do I run: a table (Mac → the app; iPhone / iPad → the app, or better an always-on Mac / Pi that points at the iPad by its `.local` name; Windows → `tci-announcer.exe`; Raspberry Pi / Linux → `tci-announcer`).
  3. Quick start for each: Go program (run it, the page opens at `http://127.0.0.1:8737/`, what the form asks, what "prefilled" means), the app.
  4. Announcing a server on another machine: IP versus name, why a `.local` name is better than an IP that DHCP changes, the SmartSDR-for-iOS example.
  5. Raspberry Pi as a service: copy the binary, install the unit, `systemctl enable --now`, open `http://<pi>.local:8737/`; the plain warning that this page has no login and anyone on the LAN can change what is announced.
  6. Checking it works: `dns-sd -B _tci._tcp` (Mac), `avahi-browse -rt _tci._tcp` (Linux), then RadioMail and JS8Call-Mobile.
  7. How it works: the records (spec §2, §3 in short), the two backends, Windows firewall prompt for UDP 5353, why the built-in responder resolves host names itself.
  8. iOS limits: background, the switch and what it costs, the local-network permission.
  9. Options: the flags, the config file location per OS.
  10. Building from source: `make build`, `make dist`, the Xcode project (set your own team for a device build).
  11. What has been tested and what has not: an honest table taken from the task reports you are given (this Mac, Docker / Avahi, the Simulator: tested; Windows at run time, an iOS device, a real Pi, RadioMail's own listing: not yet).
  12. Licence: MIT.
  Every command in the README is one you ran or one that a task report shows ran; anything else is marked as not run.
- [ ] **Step 5:** `make test` clean. Commit: `Add Makefile, systemd unit, CI workflow and README`.

---

## Amendment of 2026-12-31: one interface per remote announcement

Found by an end-to-end check after Task 10: a Bonjour client on the same Mac
as the announcer browsed an ip announcement and then hung while connecting.
The spec's §3 now has "Own address" and "Interfaces", with the measurement.
Tasks 11 and 12 implement them. They share no file.

### Task 11: Built-in responder: one interface, no OS host name (Go)

**Superseded in part by spec §3 "Interfaces":** a local announcement is one registration on all interfaces under `tci-<machine>.local`, not one per interface (Steps 3 and 5). `TestLocalRegistersOnceUnderOwnName` replaces `TestLocalRegistersPerInterface`; `TestLocalReregistersWhenInterfacesChange` and `TestLocalUntouchedWhenNothingChanges` replace `TestInterfaceGoneClosesItsRegistration`.

**Files:**
- Create: `internal/announce/route.go`, `internal/announce/route_test.go`
- Modify: `internal/announce/builtin.go`, `internal/announce/manager.go`, their tests, `internal/announce/builtin_mdns_test.go`, `internal/target/target_test.go` (example name only)

**Interfaces:**
- Consumes: `target.ProxyLabel`, the existing `Backend` / `Publication` / `Service` types, `zeroconf.RegisterProxy(instance, service, domain, port, host, ips, text, ifaces)`.
- Produces: `routeFor(ip net.IP) (iface *net.Interface, own bool, err error)` and `localInterfaces() ([]ifaceAddr, error)` in `route.go`, both reached through fields or package variables that tests replace. No change to `Backend`, `Manager.Apply` or `Manager.Status` signatures.

- [ ] **Step 1: Failing tests for `route.go`.** `TestRouteForLoopbackIsOwn` (`127.0.0.1` → own). `TestRouteForOwnAddressIsOwn` (the first address of `localInterfaces()` → own; skip when there is none). `TestUsableInterface` (a table over flags: up + multicast → usable; loopback, point-to-point, down, no multicast → not).
- [ ] **Step 2: `route.go`.** `routeFor` opens a UDP socket, `connect`s it to the address on port 9 (nothing is sent), reads the local address, and finds the interface that has it. `own` is true when the target address is itself an address of this machine. An interface that is not usable gives `iface == nil` and no error (the caller then uses all interfaces). `localInterfaces` returns every usable interface that has an IPv4 address, with that address.
- [ ] **Step 3: Failing tests for the built-in backend**, with the route functions and the register function replaced by fakes:
  - `TestIPTargetRegistersOnRoutedInterface`: register is called once with `ifaces` = the routed interface.
  - `TestIPTargetFallsBackToAllInterfaces`: route error, or `iface == nil` → `ifaces` empty.
  - `TestLocalRegistersPerInterface`: two usable interfaces `192.168.1.5` and `10.0.0.5` → two registrations, hosts `tci-192-168-1-5` and `tci-10-0-0-5`, each with its one address and its one interface; the machine's own host name is never passed to register.
  - `TestLocalWaitsWithoutNetwork`: no usable interface → the state is not "announcing" and its message is `No network yet. It will be announced when one appears.`; an interface appearing at the next tick registers it.
  - `TestTickFollowsInterfaceChange`: the routed interface changes between ticks → the old registration is closed and a new one made; an unchanged answer registers nothing again.
  - `TestInterfaceGoneClosesItsRegistration`: a local announcement loses one of two interfaces → that registration is closed, the other is untouched.
  - `TestHostnameResolvingToOwnAddressIsLocal`.
  - The shared-address tests of Task 3 keep passing or are rewritten for the new shape; none is deleted without a replacement that pins the same behaviour.
- [ ] **Step 4: Failing test in the manager:** `TestOwnAddressIsPublishedAsLocal`: an ip entry whose address `ownAddress(ip)` reports as this machine's is handed to the backend as a local service (both backends go through this).
- [ ] **Step 5: Implement.** The 60 s tick that re-resolves host names now also re-reads interfaces and routes for every publication. `Status().Target` for a local announcement is the proxy name of the interface that has the default route, else the first.
- [ ] **Step 6:** `go vet ./... && go test -race ./...` clean; `TCIA_MDNS_TEST=1 go test ./internal/announce/ -run MDNS` passes; the four cross-builds of the Global Constraints pass. In `internal/target/target_test.go` the example host name is the neutral `Johns-iPad.local.` (`johns-ipad`), as the spec's table says. Commit: `Announce remote servers on one interface; stop answering for the host name`.

### Task 12: dns_sd publisher: one interface (Swift)

**Files:**
- Create: `apple/AnnouncerCore/Sources/AnnouncerCore/InterfaceRoute.swift`, `apple/AnnouncerCore/Tests/AnnouncerCoreTests/InterfaceRouteTests.swift`
- Modify: `apple/AnnouncerCore/Sources/AnnouncerCore/DNSSDPublisher.swift`, `AnnouncerModel.swift` if it needs to pass a path-change signal, their tests, `Tests/AnnouncerCoreTests/TargetTests.swift` (example name only)

**Interfaces:**
- Consumes: `DNSServiceRegister` and `DNSServiceRegisterRecord` (both take an interface index; 0 means all), the publisher's existing retry timer and state reporting.
- Produces: `struct InterfaceRoute { static func lookup(address: String) -> Result }` with `enum Result { case own, interface(UInt32), any }`, and `static func resolveFirstAddress(host: String, timeout: TimeInterval) -> String?`. The publisher takes the lookup as an injectable closure, defaulting to the real one.

- [ ] **Step 1: Failing tests `InterfaceRouteTests`.** `testLoopbackIsOwn` (`127.0.0.1`, `::1`). `testOwnAddressIsOwn` (an address from `getifaddrs`; skipped when the machine has none). `testUnroutableIsAny` (a made-up closure result is not needed here: use an address family with no route, or skip when the machine routes everything).
- [ ] **Step 2: `InterfaceRoute.swift`.** UDP socket, `connect` (nothing is sent), `getsockname`, then `getifaddrs` to find the interface with that local address. `.any` when there is no route or the interface is loopback, point-to-point or has no `IFF_MULTICAST`. `.own` when the target address is an address of this device. `resolveFirstAddress` uses `getaddrinfo` off the main thread with the timeout.
- [ ] **Step 3: Failing publisher tests**, with the lookup injected and the existing fake of the dns_sd calls:
  - `testIPTargetRegistersOnRoutedInterface`: the record and the service are both registered with that interface index.
  - `testIPTargetFallsBackToAllInterfaces`: `.any` → index 0 for both.
  - `testOwnAddressIsRegisteredAsLocal`: no proxy record; an ordinary registration with index 0.
  - `testHostnameUsesInterfaceOfResolvedAddress`: SRV target stays the name; the index is the resolved address's interface; an unresolved name → index 0.
  - `testRecheckMovesToNewInterface`: the lookup's answer changes → on the next recheck the old registration is removed and a new one made on the new index; an unchanged answer does nothing.
  - `testLocalIsUntouched`: local stays an ordinary registration with index 0.
  - With `TCIA_MDNS_TEST=1`: `testRealProxyIsSeenOnOneInterfaceOnly`: publish an ip target that routes through a real interface (use the default gateway's address, read from the routing table; nothing is sent to it), browse `_tci._tcp`, and assert every browse result for that name carries that one interface index.
- [ ] **Step 4: Implement.** Rechecks: a 60 s timer while any non-local announcement is published, and `recheckInterfaces()` as a public method that the model calls from an `NWPathMonitor` update. The recheck never touches a registration whose answer did not change.
- [ ] **Step 5:** `swift test` clean with and without `TCIA_MDNS_TEST=1`, no new warnings; thread sanitizer run clean. In `TargetTests.swift` the example host name is the neutral `Johns-iPad.local.` (`johns-ipad`). Commit: `Announce remote servers on the interface that reaches them`.
