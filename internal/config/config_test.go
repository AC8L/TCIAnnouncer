package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tci-announcer", "config.json")
	return open(t, path), path
}

func entry(name string) Announcement {
	return Announcement{Name: name, Host: "192.168.1.50", Port: 40001, Enabled: true}
}

func add(t *testing.T, s *Store, a Announcement) Announcement {
	t.Helper()
	got, err := s.Add(a)
	if err != nil {
		t.Fatalf("Add(%+v): %v", a, err)
	}
	return got
}

func wantInvalid(t *testing.T, err error, field, substr string) {
	t.Helper()
	var v *ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("error = %v, want *ValidationError", err)
	}
	if v.Field != field || !strings.Contains(v.Error(), substr) {
		t.Fatalf("error = field %q msg %q, want field %q containing %q", v.Field, v.Msg, field, substr)
	}
}

func TestDefaultPath(t *testing.T) {
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip("no user config directory:", err)
	}
	got, err := DefaultPath()
	if err != nil || got != filepath.Join(dir, "tci-announcer", "config.json") {
		t.Fatalf("DefaultPath() = %q, %v", got, err)
	}
}

func TestOpenMissingFileIsEmpty(t *testing.T) {
	s, path := newStore(t)
	c := s.Get()
	if c.Version != 1 || len(c.Announcements) != 0 || c.Announcements == nil {
		t.Fatalf("Get() = %#v, want version 1 and an empty, non-nil list", c)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open created the file (stat error = %v)", err)
	}
}

func TestOpenCorruptFileIsErrorAndUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("Open error = %v, want one naming the file", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{not json" {
		t.Fatalf("file = %q, %v; want it unchanged", b, err)
	}
}

func TestOpenNewerVersionIsErrorAndUntouched(t *testing.T) {
	for _, content := range []string{
		`{"version":2,"announcements":[]}`,
		`{"version":2,"announcements":{"a new":"shape"}}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "newer version") {
			t.Errorf("Open(%s) error = %v, want one saying a newer version wrote it", content, err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != content {
			t.Errorf("file = %q, %v; want it unchanged", b, err)
		}
	}
}

func TestOpenWithoutVersionIsVersionOne(t *testing.T) {
	for _, content := range []string{`{"announcements":[]}`, `{"version":0}`, `{"version":1}`} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := open(t, path).Get().Version; got != 1 {
			t.Errorf("Open(%s): version = %d, want 1", content, got)
		}
	}
}

func TestAddPersistsAndAssignsID(t *testing.T) {
	s, path := newStore(t)
	got := add(t, s, Announcement{Name: " FLEX ", Host: " 192.168.1.50 ", Port: 40001, Enabled: true})
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(got.ID) {
		t.Errorf("ID = %q", got.ID)
	}
	if got.Name != "FLEX" || got.Host != "192.168.1.50" || got.Port != 40001 || !got.Enabled {
		t.Errorf("Add = %+v", got)
	}
	again := open(t, path).Get()
	if !reflect.DeepEqual(again.Announcements, []Announcement{got}) || again.Version != 1 {
		t.Errorf("reopened = %+v, want %+v", again, got)
	}
}

func TestEmptyHostIsStoredAsLocalhost(t *testing.T) {
	s, _ := newStore(t)
	for i, host := range []string{"", "  ", ".", "[]"} {
		a := entry("radio " + strconv.Itoa(i))
		a.Host = host
		if got := add(t, s, a); got.Host != "localhost" {
			t.Errorf("host %q stored as %q, want localhost", host, got.Host)
		}
	}
}

func TestValidation(t *testing.T) {
	s, _ := newStore(t)

	_, err := s.Add(entry("  "))
	wantInvalid(t, err, "name", "name")

	bad := entry("A")
	bad.Host = "bad host"
	_, err = s.Add(bad)
	wantInvalid(t, err, "host", "spaces")

	bad = entry("A")
	bad.Port = 0
	_, err = s.Add(bad)
	wantInvalid(t, err, "port", "port")

	add(t, s, entry("FLEX"))
	_, err = s.Add(entry("flex"))
	wantInvalid(t, err, "name", "already")

	other := add(t, s, entry("Other"))
	_, err = s.Update(other.ID, entry("Flex"))
	wantInvalid(t, err, "name", "already")

	if n := len(s.Get().Announcements); n != 2 {
		t.Fatalf("%d entries after refused changes, want 2", n)
	}
}

func TestUpdateMayKeepItsOwnName(t *testing.T) {
	s, path := newStore(t)
	a := add(t, s, entry("FLEX"))
	change := entry("flex")
	change.ID = "ignored"
	change.Port = 50001
	change.Enabled = false
	got, err := s.Update(a.ID, change)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	want := Announcement{ID: a.ID, Name: "flex", Host: "192.168.1.50", Port: 50001}
	if got != want {
		t.Fatalf("Update = %+v, want %+v", got, want)
	}
	if c := open(t, path).Get(); !reflect.DeepEqual(c.Announcements, []Announcement{want}) {
		t.Fatalf("reopened = %+v", c)
	}
}

func TestUpdateUnknownID(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Update("00000000", entry("FLEX")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestDeleteUnknownID(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Delete("00000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestDelete(t *testing.T) {
	s, path := newStore(t)
	a := add(t, s, entry("A"))
	b := add(t, s, entry("B"))
	if err := s.Delete(a.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	for _, c := range []Config{s.Get(), open(t, path).Get()} {
		if !reflect.DeepEqual(c.Announcements, []Announcement{b}) {
			t.Fatalf("after Delete = %+v, want only %+v", c.Announcements, b)
		}
	}
}

func TestLimit(t *testing.T) {
	s, _ := newStore(t)
	for i := range MaxAnnouncements {
		add(t, s, entry("radio "+strconv.Itoa(i)))
	}
	_, err := s.Add(entry("one too many"))
	wantInvalid(t, err, "", "16")
}

func TestGetReturnsCopy(t *testing.T) {
	s, _ := newStore(t)
	add(t, s, entry("FLEX"))
	s.Get().Announcements[0].Name = "changed"
	if got := s.Get().Announcements[0].Name; got != "FLEX" {
		t.Fatalf("Name = %q after changing a copy", got)
	}
}

func TestSaveIsAtomic(t *testing.T) {
	s, path := newStore(t)
	add(t, s, entry("FLEX"))
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != "config.json" {
		t.Fatalf("directory holds %v, want only config.json", files)
	}
}

func TestFailedSaveChangesNothing(t *testing.T) {
	s, path := newStore(t)
	a := add(t, s, entry("FLEX"))
	// A directory where the file should be makes the rename fail.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(entry("Other")); err == nil {
		t.Fatal("Add succeeded, want a save error")
	}
	if err := s.Delete(a.ID); err == nil {
		t.Fatal("Delete succeeded, want a save error")
	}
	if c := s.Get(); !reflect.DeepEqual(c.Announcements, []Announcement{a}) {
		t.Fatalf("Get() = %+v, want unchanged", c.Announcements)
	}
	if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
		t.Fatalf("temporary file left behind: %v, %v", files, err)
	}
}
