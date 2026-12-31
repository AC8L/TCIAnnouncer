// Package web is the program's user interface: the HTTP API (design spec,
// section 5.1) and the page that uses it.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AC8L/TCIAnnouncer/internal/announce"
	"github.com/AC8L/TCIAnnouncer/internal/config"
	"github.com/AC8L/TCIAnnouncer/internal/target"
	"github.com/AC8L/TCIAnnouncer/internal/tciprobe"
)

const (
	maxBody     = 64 << 10
	findTimeout = 5 * time.Second // a probe or a detection
)

//go:embed static
var static embed.FS

// Options is what the server needs to know about the program around it.
type Options struct {
	Version      string
	Backend      string // announce backend name, for display
	Hostname     string // os.Hostname()
	LoopbackOnly bool   // the listener is bound to loopback only: enforce the Host check
	// Seams for tests; nil means the real ones.
	Detect func(ctx context.Context) []tciprobe.Found
	Probe  func(ctx context.Context, host string, port int) (tciprobe.Info, error)
}

// Server serves the API and the page.
type Server struct {
	store *config.Store
	mgr   *announce.Manager
	opt   Options

	// mu keeps a change to the store and the Apply that follows it together,
	// so that an older list is never applied after a newer one.
	mu sync.Mutex
}

// New returns a Server over the settings and the announcements.
func New(store *config.Store, mgr *announce.Manager, opt Options) *Server {
	if opt.Detect == nil {
		opt.Detect = tciprobe.DetectLocal
	}
	if opt.Probe == nil {
		opt.Probe = tciprobe.Probe
	}
	return &Server{store: store, mgr: mgr, opt: opt}
}

// Handler returns the handler for the whole site.
func (s *Server) Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "there is no such address in this program")
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/announcements", s.create)
	mux.HandleFunc("PUT /api/announcements/{id}", s.update)
	mux.HandleFunc("DELETE /api/announcements/{id}", s.remove)
	mux.HandleFunc("GET /api/detect", s.detect)
	mux.HandleFunc("POST /api/probe", s.probe)
	return s.guard(mux)
}

// guard refuses requests that another web site could make a browser send.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.opt.LoopbackOnly && !isLoopbackHost(r.Host) {
			// A name that resolves to 127.0.0.1 only for the attacker (DNS rebinding).
			writeError(w, http.StatusForbidden, "open this page as http://localhost or http://127.0.0.1")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				writeError(w, http.StatusForbidden, "requests from other web sites are refused")
				return
			}
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "send the request as application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether a Host header names this machine's loopback.
func isLoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil { // no port
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

type stateEntry struct {
	config.Announcement
	Status announce.Status `json:"status"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	list := []stateEntry{}
	for _, a := range s.store.Get().Announcements {
		list = append(list, stateEntry{a, s.mgr.Status(a.ID)})
	}
	writeJSON(w, http.StatusOK, struct {
		Version       string       `json:"version"`
		Backend       string       `json:"backend"`
		Hostname      string       `json:"hostname"`
		Announcements []stateEntry `json:"announcements"`
	}{s.opt.Version, s.opt.Backend, s.opt.Hostname, list})
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var a config.Announcement
	if !readJSON(w, r, &a) {
		return
	}
	err := s.change(func() (err error) {
		a, err = s.store.Add(a)
		return err
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	var a config.Announcement
	if !readJSON(w, r, &a) {
		return
	}
	err := s.change(func() (err error) {
		a, err = s.store.Update(r.PathValue("id"), a)
		return err
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	err := s.change(func() error { return s.store.Delete(r.PathValue("id")) })
	if err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// change mutates the store and, if that worked, brings the announcements in
// step with it.
func (s *Server) change(mutate func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := mutate(); err != nil {
		return err
	}
	s.mgr.Apply(s.store.Get().Announcements)
	return nil
}

func (s *Server) detect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), findTimeout)
	defer cancel()

	type server struct {
		Port             int    `json:"port"`
		Device           string `json:"device"`
		Protocol         string `json:"protocol"`
		Version          string `json:"version"`
		LoopbackOnly     bool   `json:"loopbackOnly"`
		SuggestedName    string `json:"suggestedName"`
		AlreadyAnnounced bool   `json:"alreadyAnnounced"`
	}
	found := s.opt.Detect(ctx)
	announced := map[int]bool{} // ports of this machine that have an entry
	for _, a := range s.store.Get().Announcements {
		if t, err := target.Classify(a.Host); err == nil && t.Kind == target.Local {
			announced[a.Port] = true
		}
	}
	servers := []server{}
	for _, f := range found {
		servers = append(servers, server{
			Port:             f.Port,
			Device:           f.Info.Device,
			Protocol:         f.Info.Protocol,
			Version:          f.Info.Version,
			LoopbackOnly:     f.LoopbackOnly,
			SuggestedName:    target.SuggestName(f.Info.Device, target.Target{Kind: target.Local}, s.opt.Hostname),
			AlreadyAnnounced: announced[f.Port],
		})
	}
	writeJSON(w, http.StatusOK, struct {
		Found []server `json:"found"`
	}{servers})
}

func (s *Server) probe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	t, err := target.Classify(req.Host)
	if err != nil {
		writeFieldError(w, "host", err.Error())
		return
	}
	if err := target.ValidatePort(req.Port); err != nil {
		writeFieldError(w, "port", err.Error())
		return
	}
	host := "127.0.0.1"
	switch t.Kind {
	case target.IP:
		host = t.IP.String()
	case target.Hostname:
		host = t.Host
	}

	ctx, cancel := context.WithTimeout(r.Context(), findTimeout)
	defer cancel()
	info, err := s.opt.Probe(ctx, host, req.Port)
	if err != nil {
		message := tciprobe.ErrNotTCI.Error()
		if !errors.Is(err, tciprobe.ErrNotTCI) {
			message = fmt.Sprintf("the server did not answer at %s: check that it is running and that the host and port are right",
				net.JoinHostPort(host, strconv.Itoa(req.Port)))
		}
		writeJSON(w, http.StatusOK, struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}{false, message})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK            bool   `json:"ok"`
		Device        string `json:"device"`
		Protocol      string `json:"protocol"`
		Version       string `json:"version"`
		SuggestedName string `json:"suggestedName"`
	}{true, info.Device, info.Protocol, info.Version, target.SuggestName(info.Device, t, s.opt.Hostname)})
}

// readJSON reads the request body into v. When it cannot, it answers the
// request and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	// The whole body first: the limit holds even when the JSON ends before it.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "the request is too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "the request did not arrive complete: try again")
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeFieldError(w, "", "the request is not the JSON that was expected")
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, err error) {
	var invalid *config.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeFieldError(w, invalid.Field, invalid.Msg)
	case errors.Is(err, config.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// writeFieldError refuses input, naming the field at fault ("" for none).
func writeFieldError(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusBadRequest, struct {
		Error string `json:"error"`
		Field string `json:"field"`
	}{message, field})
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) // a client that went away is no problem
}
