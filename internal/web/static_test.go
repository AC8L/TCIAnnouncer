package web

import (
	"mime"
	"net/http"
	"strings"
	"testing"
)

// The page is served whole from the program: it has the elements others rely
// on, its script and style arrive with the right types, and nothing comes from
// elsewhere (a Pi on a LAN with no internet).
func TestPage(t *testing.T) {
	// Windows takes the types from its registry, where any program may have
	// changed them. A browser refuses a script with the wrong one.
	for _, ext := range []string{".html", ".js", ".css"} {
		was := mime.TypeByExtension(ext)
		mime.AddExtensionType(ext, "application/x-wrong")
		t.Cleanup(func() { mime.AddExtensionType(ext, was) })
	}
	f := newFixture(t, nil)
	all := ""
	for _, file := range []struct{ path, contentType string }{
		{"/", "text/html; charset=utf-8"},
		{"/app.js", "text/javascript; charset=utf-8"},
		{"/style.css", "text/css; charset=utf-8"},
	} {
		w := f.do("GET", file.path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", file.path, w.Code)
		}
		if got := w.Header().Get("Content-Type"); got != file.contentType {
			t.Errorf("GET %s: content type %q, want %q", file.path, got, file.contentType)
		}
		body := w.Body.String()
		switch file.path {
		case "/":
			for _, id := range []string{"announcements", "add-form", "f-name", "f-host", "f-port",
				"f-test", "f-save", "detected-note", "form-error"} {
				if !strings.Contains(body, `id="`+id+`"`) {
					t.Errorf("the page has no element with id %q", id)
				}
			}
		case "/app.js":
			if strings.Contains(body, "innerHTML") {
				t.Error("app.js uses innerHTML: set text with textContent")
			}
		}
		all += body
	}
	for _, scheme := range []string{"http://", "https://"} {
		if strings.Contains(all, scheme) {
			t.Errorf("the page refers to %s: it must need nothing but the program", scheme)
		}
	}
}
