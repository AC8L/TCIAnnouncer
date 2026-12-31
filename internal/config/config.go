// Package config keeps the announcements in a JSON file.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// MaxAnnouncements is the most entries a config holds.
const MaxAnnouncements = 16

const version = 1

// Announcement is one TCI server to announce.
type Announcement struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Enabled bool   `json:"enabled"`
}

// Config is the content of the config file.
type Config struct {
	Version       int            `json:"version"`
	Announcements []Announcement `json:"announcements"`
}

// ValidationError says which input was refused and why.
type ValidationError struct{ Field, Msg string } // Field: "name" | "host" | "port" | ""

func (e *ValidationError) Error() string { return e.Msg }

// ErrNotFound is returned for an unknown announcement id.
var ErrNotFound = errors.New("no such announcement")

// Store is the config file and its content. It is safe for concurrent use.
type Store struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

// DefaultPath is <user config dir>/tci-announcer/config.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the settings folder, use --config to name a file: %w", err)
	}
	return filepath.Join(dir, "tci-announcer", "config.json"), nil
}

// Open reads the config at path. A missing file is an empty config; a file
// that does not parse, or that a newer version of the program wrote, is an
// error and is left as it is.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("cannot read the settings file: %w", err)
	default:
		// The version first: a newer format may not parse as this one.
		var head struct {
			Version int `json:"version"`
		}
		if json.Unmarshal(b, &head) == nil && head.Version > version {
			return nil, fmt.Errorf("the settings file %s was written by a newer version of this program: update the program, or name another file with --config", path)
		}
		if err := json.Unmarshal(b, &s.cfg); err != nil {
			return nil, fmt.Errorf("the settings file %s is damaged, repair or remove it: %w", path, err)
		}
	}
	s.cfg.Version = version
	return s, nil
}

// Get returns a copy of the config.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Not slices.Clone: an empty list must stay non-nil so it encodes as [].
	return Config{
		Version:       s.cfg.Version,
		Announcements: append([]Announcement{}, s.cfg.Announcements...),
	}
}

// Add checks a, gives it an id and saves it.
func (s *Store) Add(a Announcement) (Announcement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cfg.Announcements) >= MaxAnnouncements {
		return Announcement{}, &ValidationError{Msg: fmt.Sprintf("there can be at most %d announcements: delete one first", MaxAnnouncements)}
	}
	a.ID = ""
	a, err := s.check(a)
	if err != nil {
		return Announcement{}, err
	}
	if a.ID, err = s.newID(); err != nil {
		return Announcement{}, err
	}
	if err := s.save(append(slices.Clone(s.cfg.Announcements), a)); err != nil {
		return Announcement{}, err
	}
	return a, nil
}

// Update replaces the entry with the given id.
func (s *Store) Update(id string, a Announcement) (Announcement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Announcement{}, ErrNotFound
	}
	a.ID = id
	a, err := s.check(a)
	if err != nil {
		return Announcement{}, err
	}
	list := slices.Clone(s.cfg.Announcements)
	list[i] = a
	if err := s.save(list); err != nil {
		return Announcement{}, err
	}
	return a, nil
}

// Delete removes the entry with the given id.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrNotFound
	}
	return s.save(slices.Delete(slices.Clone(s.cfg.Announcements), i, i+1))
}

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.cfg.Announcements, func(a Announcement) bool { return a.ID == id })
}

// check returns a in its stored form. a.ID is the entry being replaced, or
// empty for a new one.
func (s *Store) check(a Announcement) (Announcement, error) {
	name, err := target.NormalizeName(a.Name)
	if err != nil {
		return a, &ValidationError{Field: "name", Msg: err.Error()}
	}
	a.Name = name
	a.Host = strings.TrimSpace(a.Host)
	if _, err := target.Classify(a.Host); err != nil {
		return a, &ValidationError{Field: "host", Msg: err.Error()}
	}
	if target.IsEmpty(a.Host) {
		a.Host = "localhost"
	}
	if err := target.ValidatePort(a.Port); err != nil {
		return a, &ValidationError{Field: "port", Msg: err.Error()}
	}
	for _, other := range s.cfg.Announcements {
		if other.ID != a.ID && strings.EqualFold(other.Name, a.Name) {
			return a, &ValidationError{Field: "name", Msg: fmt.Sprintf("the name %q is already used: choose another", other.Name)}
		}
	}
	return a, nil
}

func (s *Store) newID() (string, error) {
	var b [4]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		if id := hex.EncodeToString(b[:]); s.index(id) < 0 {
			return id, nil
		}
	}
}

// save writes the list to the file and, only if that worked, keeps it.
func (s *Store) save(list []Announcement) error {
	cfg := Config{Version: version, Announcements: list}
	if err := writeFile(s.path, cfg); err != nil {
		return fmt.Errorf("cannot save the settings: %w", err)
	}
	s.cfg = cfg
	return nil
}

// writeFile replaces path atomically: a temporary file beside it, then rename.
func writeFile(path string, cfg Config) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op once renamed
	_, err = f.Write(append(b, '\n'))
	err = errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
