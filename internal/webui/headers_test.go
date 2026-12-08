package webui

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// cspSources returns the sources the policy lists for directive.
func cspSources(policy, directive string) []string {
	for d := range strings.SplitSeq(policy, ";") {
		f := strings.Fields(d)
		if len(f) > 0 && f[0] == directive {
			return f[1:]
		}
	}
	return nil
}

// The VOD player plays a recording through hls.js, which hands the <video>
// a MediaSource as a blob: URL, and its tracks are blob: URLs too. A
// media-src without blob: makes the browser refuse them, and the player
// shows nothing.
func TestCSPLetsThePlayerUseBlobMedia(t *testing.T) {
	rec := httptest.NewRecorder()
	securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
		ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	policy := rec.Header().Get("Content-Security-Policy")
	media := cspSources(policy, "media-src")
	if !slices.Contains(media, "blob:") {
		t.Errorf("media-src = %q, want it to allow blob:", media)
	}
	if !slices.Contains(media, "'self'") {
		t.Errorf("media-src = %q, want it to keep 'self' for files and HLS segments", media)
	}
	// Nothing else should gain blob: along the way.
	for _, d := range []string{"default-src", "script-src", "connect-src", "object-src"} {
		if slices.Contains(cspSources(policy, d), "blob:") {
			t.Errorf("%s allows blob:", d)
		}
	}
}
