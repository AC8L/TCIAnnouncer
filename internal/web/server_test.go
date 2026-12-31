package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/AC8L/TCIAnnouncer/internal/announce"
	"github.com/AC8L/TCIAnnouncer/internal/config"
	"github.com/AC8L/TCIAnnouncer/internal/tciprobe"
)

type fakeBackend struct {
	mu   sync.Mutex
	pubs []*fakePub
}

type fakePub struct {
	backend *fakeBackend
	svc     announce.Service
	closed  bool
}

func (b *fakeBackend) Name() string { return "fake" }
func (b *fakeBackend) Close() error { return nil }

func (b *fakeBackend) Publish(svc announce.Service, _ func(announce.State)) (announce.Publication, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := &fakePub{backend: b, svc: svc}
	b.pubs = append(b.pubs, p)
	return p, nil
}

func (p *fakePub) Close() error {
	p.backend.mu.Lock()
	defer p.backend.mu.Unlock()
	p.closed = true
	return nil
}

type fixture struct {
	t       *testing.T
	store   *config.Store
	backend *fakeBackend
	handler http.Handler
}

func newFixture(t *testing.T, change func(*Options)) *fixture {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	backend := &fakeBackend{}
	mgr := announce.NewManager(backend)
	t.Cleanup(func() { mgr.Close() })
	opt := Options{
		Version:  "test",
		Backend:  "fake",
		Hostname: "Mac.local",
		Detect:   func(context.Context) []tciprobe.Found { return nil },
		Probe: func(context.Context, string, int) (tciprobe.Info, error) {
			return tciprobe.Info{}, errors.New("no probe expected")
		},
	}
	if change != nil {
		change(&opt)
	}
	return &fixture{t: t, store: store, backend: backend, handler: New(store, mgr, opt).Handler()}
}

func (f *fixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

// do sends a request as the page does: a body is declared as JSON.
func (f *fixture) do(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "localhost:8737"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	return f.serve(r)
}

// expect checks the status and, when want is not empty, that the body is the
// same JSON.
func (f *fixture) expect(w *httptest.ResponseRecorder, status int, want string) {
	f.t.Helper()
	if w.Code != status {
		f.t.Fatalf("status %d, want %d; body %s", w.Code, status, w.Body)
	}
	if want == "" {
		return
	}
	var got, wanted any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		f.t.Fatalf("body %q: %v", w.Body, err)
	}
	if err := json.Unmarshal([]byte(want), &wanted); err != nil {
		f.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wanted) {
		f.t.Fatalf("body %s, want %s", w.Body, want)
	}
}

func (f *fixture) errorBody(w *httptest.ResponseRecorder, status int) (body struct{ Error, Field string }) {
	f.t.Helper()
	f.expect(w, status, "")
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		f.t.Fatalf("Content-Type %q, want JSON; body %s", ct, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error == "" {
		f.t.Fatalf("no error text in %q (%v)", w.Body, err)
	}
	return body
}

const entryA = `{"name":"A","host":"192.168.1.50","port":40001,"enabled":true}`

func TestStateEmpty(t *testing.T) {
	f := newFixture(t, nil)
	f.expect(f.do("GET", "/api/state", ""), 200,
		`{"version":"test","backend":"fake","hostname":"Mac.local","announcements":[]}`)
}

func TestCreateListUpdateDelete(t *testing.T) {
	f := newFixture(t, nil)

	w := f.do("POST", "/api/announcements", entryA)
	f.expect(w, 201, "")
	var created config.Announcement
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("no id in %s (%v)", w.Body, err)
	}
	if len(f.backend.pubs) != 1 || f.backend.pubs[0].svc.Instance != "A" {
		t.Fatalf("published %+v, want A once", f.backend.pubs)
	}

	entry := `"id":"` + created.ID + `","name":"A","host":"192.168.1.50","port":40001`
	f.expect(f.do("GET", "/api/state", ""), 200,
		`{"version":"test","backend":"fake","hostname":"Mac.local","announcements":[{`+entry+
			`,"enabled":true,"status":{"state":"starting"}}]}`)

	f.expect(f.do("PUT", "/api/announcements/"+created.ID, strings.Replace(entryA, "true", "false", 1)), 200,
		`{`+entry+`,"enabled":false}`)
	if !f.backend.pubs[0].closed {
		t.Fatal("disabling did not withdraw the announcement")
	}

	w = f.do("DELETE", "/api/announcements/"+created.ID, "")
	f.expect(w, 204, "")
	if w.Body.Len() != 0 {
		t.Fatalf("body %q with 204", w.Body)
	}
	f.errorBody(f.do("DELETE", "/api/announcements/"+created.ID, ""), 404)
}

func TestDeleteWithdraws(t *testing.T) {
	f := newFixture(t, nil)
	f.expect(f.do("POST", "/api/announcements", entryA), 201, "")
	f.expect(f.do("DELETE", "/api/announcements/"+f.store.Get().Announcements[0].ID, ""), 204, "")
	if !f.backend.pubs[0].closed {
		t.Fatal("deleting did not withdraw the announcement")
	}
}

func TestValidationErrors(t *testing.T) {
	f := newFixture(t, nil)
	for _, c := range []struct{ body, field string }{
		{`{"name":"A","host":"bad host","port":40001}`, "host"},
		{`{"name":"A","host":"192.168.1.50","port":0}`, "port"},
		{`{"name":"","host":"192.168.1.50","port":1}`, "name"},
		{`{not json`, ""},
		{`{"name":"A","port":"40001"}`, ""},
	} {
		if got := f.errorBody(f.do("POST", "/api/announcements", c.body), 400); got.Field != c.field {
			t.Errorf("%s: field %q, want %q", c.body, got.Field, c.field)
		}
	}
	f.errorBody(f.do("PUT", "/api/announcements/nope", entryA), 404)
	if n := len(f.store.Get().Announcements); n != 0 || len(f.backend.pubs) != 0 {
		t.Fatalf("%d entries stored, %d published after refused input", n, len(f.backend.pubs))
	}
}

var flex = tciprobe.Info{Protocol: "CommonRadio", Version: "2.1", Device: "FLEX-6700"}

func TestDetect(t *testing.T) {
	var found []tciprobe.Found
	f := newFixture(t, func(o *Options) {
		o.Detect = func(context.Context) []tciprobe.Found { return found }
	})
	f.expect(f.do("GET", "/api/detect", ""), 200, `{"found":[]}`)

	found = []tciprobe.Found{{Port: 40001, Info: flex, LoopbackOnly: true}}
	want := func(announced string) string {
		return `{"found":[{"port":40001,"device":"FLEX-6700","protocol":"CommonRadio","version":"2.1",` +
			`"loopbackOnly":true,"suggestedName":"FLEX-6700 on Mac","alreadyAnnounced":` + announced + `}]}`
	}
	f.expect(f.do("GET", "/api/detect", ""), 200, want("false"))

	// Another machine's server on the same port is not this one.
	f.expect(f.do("POST", "/api/announcements", entryA), 201, "")
	f.expect(f.do("GET", "/api/detect", ""), 200, want("false"))

	f.expect(f.do("POST", "/api/announcements", `{"name":"B","host":"localhost","port":40001}`), 201, "")
	f.expect(f.do("GET", "/api/detect", ""), 200, want("true"))
}

func TestProbe(t *testing.T) {
	var sawHost string
	var probeErr error
	f := newFixture(t, func(o *Options) {
		o.Probe = func(ctx context.Context, host string, port int) (tciprobe.Info, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("the probe has no deadline")
			}
			sawHost = host
			return flex, probeErr
		}
	})
	probe := func(host string) *httptest.ResponseRecorder {
		return f.do("POST", "/api/probe", `{"host":"`+host+`","port":40001}`)
	}

	f.expect(probe("192.168.1.50"), 200, `{"ok":true,"device":"FLEX-6700","protocol":"CommonRadio",`+
		`"version":"2.1","suggestedName":"FLEX-6700 at 192.168.1.50"}`)
	if sawHost != "192.168.1.50" {
		t.Errorf("probed %q", sawHost)
	}
	for host, want := range map[string]string{"": "127.0.0.1", "Shack.lan.": "shack.lan", "[fd00::1]": "fd00::1"} {
		f.expect(probe(host), 200, "")
		if sawHost != want {
			t.Errorf("host %q: probed %q, want %q", host, sawHost, want)
		}
	}

	probeErr = tciprobe.ErrNotTCI
	f.expect(probe("192.168.1.50"), 200, `{"ok":false,"error":"`+tciprobe.ErrNotTCI.Error()+`"}`)

	probeErr = errors.New("dial tcp: i/o timeout")
	f.expect(probe("192.168.1.50"), 200, `{"ok":false,"error":"the server did not answer at `+
		`192.168.1.50:40001: check that it is running and that the host and port are right"}`)

	if got := f.errorBody(probe("bad host"), 400); got.Field != "host" {
		t.Errorf("field %q, want host", got.Field)
	}
	if got := f.errorBody(f.do("POST", "/api/probe", `{"host":"a","port":70000}`), 400); got.Field != "port" {
		t.Errorf("field %q, want port", got.Field)
	}
}

func TestSecurity(t *testing.T) {
	post := func(contentType, host, origin, body string) *http.Request {
		r := httptest.NewRequest("POST", "/api/announcements", strings.NewReader(body))
		r.Host = host
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	get := func(path, host string) *http.Request {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		return r
	}
	const local = "127.0.0.1:8737"

	t.Run("content type", func(t *testing.T) {
		f := newFixture(t, nil)
		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
			f.errorBody(f.serve(post(ct, local, "", entryA)), 415)
		}
		put := httptest.NewRequest("PUT", "/api/announcements/x", strings.NewReader(entryA))
		put.Host = local
		f.errorBody(f.serve(put), 415)
		probe := httptest.NewRequest("POST", "/api/probe", strings.NewReader(`{}`))
		probe.Host = local
		f.errorBody(f.serve(probe), 415)
		f.expect(f.serve(post("application/json; charset=utf-8", local, "", entryA)), 201, "")
	})

	t.Run("origin", func(t *testing.T) {
		f := newFixture(t, nil)
		for _, origin := range []string{"http://evil.example", "http://127.0.0.1:9999", "null"} {
			f.errorBody(f.serve(post("application/json", local, origin, entryA)), 403)
		}
		if n := len(f.store.Get().Announcements); n != 0 {
			t.Fatalf("%d entries stored", n)
		}
		f.expect(f.serve(post("application/json", local, "http://"+local, entryA)), 201, "")
	})

	t.Run("loopback only", func(t *testing.T) {
		f := newFixture(t, func(o *Options) { o.LoopbackOnly = true })
		for _, path := range []string{"/", "/api/state"} {
			for _, host := range []string{"evil.example:8737", "evil.example", "pi.local:8737"} {
				f.errorBody(f.serve(get(path, host)), 403)
			}
			for _, host := range []string{"localhost:8737", local, "[::1]:8737", "localhost", "[::1]", "127.0.0.2:8737"} {
				f.expect(f.serve(get(path, host)), 200, "")
			}
		}
	})

	// A name of the attacker's that leads to this machine (DNS rebinding) passes
	// the Origin check, so only names that can be nobody else's are taken.
	t.Run("listening to the network", func(t *testing.T) {
		f := newFixture(t, func(o *Options) { o.Hostname, o.ListenHost = "Pi.lan", "radio.example" })
		for _, host := range []string{"192.168.1.5:8737", "192.168.1.5", "[fd00::5]:8737", "[fd00::5]", local,
			"localhost:8737", "pi:8737", "PI.local:8737", "pi.lan:8737", "radio.example:8737"} {
			f.expect(f.serve(get("/api/state", host)), 200, "")
		}
		for _, host := range []string{"evil.example:8737", "evil.example", "pi.evil.example:8737", "pi.local.evil.example", ".local", ""} {
			if got := f.errorBody(f.serve(get("/api/state", host)), 403); !strings.Contains(got.Error, "Pi.local") {
				t.Errorf("%q: the refusal %q does not say what to open", host, got.Error)
			}
			r := post("application/json", host, "http://"+host, entryA)
			f.errorBody(f.serve(r), 403)
		}
	})

	t.Run("no host name", func(t *testing.T) {
		f := newFixture(t, func(o *Options) { o.Hostname = "" })
		for _, host := range []string{"", ".local", ":8737", "evil.example"} {
			f.errorBody(f.serve(get("/api/state", host)), 403)
		}
		f.expect(f.serve(get("/api/state", "192.168.1.5:8737")), 200, "")
	})

	// "--listen myname:8737" where myname leads to loopback: its own address works.
	t.Run("listen name on loopback", func(t *testing.T) {
		f := newFixture(t, func(o *Options) { o.LoopbackOnly, o.ListenHost = true, "myname" })
		f.expect(f.serve(get("/", "myname:8737")), 200, "")
		f.errorBody(f.serve(get("/", "192.168.1.5:8737")), 403)
	})

	t.Run("other sites", func(t *testing.T) {
		detected := false
		f := newFixture(t, func(o *Options) {
			o.Detect = func(context.Context) []tciprobe.Found { detected = true; return nil }
		})
		from := func(site, path string) *http.Request {
			r := get(path, local)
			r.Header.Set("Sec-Fetch-Site", site)
			return r
		}
		f.errorBody(f.serve(from("cross-site", "/api/detect")), 403)
		if detected {
			t.Error("a request from another site started a detection")
		}
		for _, site := range []string{"same-origin", "none"} {
			f.expect(f.serve(from(site, "/api/detect")), 200, "")
		}
		f.expect(f.serve(from("cross-site", "/")), 200, "") // a link to the page
	})

	t.Run("headers", func(t *testing.T) {
		f := newFixture(t, func(o *Options) { o.LoopbackOnly = true })
		for _, r := range []*http.Request{get("/", local), get("/app.js", local), get("/api/state", local), get("/", "evil.example")} {
			h := f.serve(r).Header()
			for name, want := range map[string]string{
				"X-Frame-Options":         "DENY",
				"X-Content-Type-Options":  "nosniff",
				"Content-Security-Policy": "frame-ancestors 'none'",
			} {
				if got := h.Get(name); !strings.Contains(got, want) {
					t.Errorf("%s%s: %s is %q, want %q", r.Host, r.URL, name, got, want)
				}
			}
		}
	})

	t.Run("large body", func(t *testing.T) {
		f := newFixture(t, nil)
		padding := strings.Repeat(" ", 70<<10)
		// The second is complete JSON well before the limit.
		for _, body := range []string{`{"name":"` + padding + `"}`, entryA + padding} {
			f.errorBody(f.serve(post("application/json", local, "", body)), 413)
		}
		if n := len(f.store.Get().Announcements); n != 0 {
			t.Fatalf("%d entries stored", n)
		}
	})
}

func TestIndexServed(t *testing.T) {
	f := newFixture(t, nil)
	w := f.do("GET", "/", "")
	f.expect(w, 200, "")
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type %q", ct)
	}
}

func TestUnknownAPIPath(t *testing.T) {
	f := newFixture(t, nil)
	f.errorBody(f.do("GET", "/api/nope", ""), 404)
}
