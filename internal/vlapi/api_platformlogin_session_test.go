package vlapi

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// TestKeepSessionOnly covers the date the desktop gives a session-only login
// cookie so its webview keeps it across an app restart: the same cookie coming
// back dated stays undated in the stored jar, and anything the platform
// changed keeps the platform's expiry.
func TestKeepSessionOnly(t *testing.T) {
	prev := platformauth.Session{Cookies: []platformauth.Cookie{
		{Name: "AuthTicket", Value: "t1", Domain: ".sooplive.com", Path: "/"},
		{Name: "UserTicket", Value: "u1", Domain: ".sooplive.com", Path: "/"},
		{Name: "dated", Value: "d1", Domain: ".sooplive.com", Path: "/", Expires: 100},
		{Name: "rotated", Value: "r1", Domain: ".sooplive.com", Path: "/"},
	}}
	appDate := time.Now().Add(30 * 24 * time.Hour).Unix()
	sess := platformauth.Session{Cookies: []platformauth.Cookie{
		// Dated by the desktop, value unchanged.
		{Name: "AuthTicket", Value: "t1", Domain: ".sooplive.com", Path: "/", Expires: appDate},
		// Still undated.
		{Name: "UserTicket", Value: "u1", Domain: ".sooplive.com", Path: "/"},
		// The platform's own expiry, renewed.
		{Name: "dated", Value: "d1", Domain: ".sooplive.com", Path: "/", Expires: 200},
		// A new value the platform set with an expiry.
		{Name: "rotated", Value: "r2", Domain: ".sooplive.com", Path: "/", Expires: 300},
		// A cookie prev did not hold.
		{Name: "new", Value: "n1", Domain: ".sooplive.com", Path: "/", Expires: 400},
	}}

	keepSessionOnly(&sess, prev)

	want := map[string]int64{"AuthTicket": 0, "UserTicket": 0, "dated": 200, "rotated": 300, "new": 400}
	for _, c := range sess.Cookies {
		if c.Expires != want[c.Name] {
			t.Errorf("%s: expires = %d, want %d", c.Name, c.Expires, want[c.Name])
		}
	}
}

// TestAccountLoginRefreshKeepsSessionOnlyLogin drives platformlogin.set the way
// the desktop does for a SOOP login whose session cookie has no expiry: the
// sign-in stores it undated, and the refreshes after the desktop dated it in
// its webview neither show that date as the login's expiry nor let it expire
// the login.
func TestAccountLoginRefreshKeepsSessionOnlyLogin(t *testing.T) {
	keyring.MockInit()
	nc, kv := newTestNATSKV(t)
	store := platformauth.NewStore(platformauth.WithFilePath(filepath.Join(t.TempDir(), "cookies.json")))
	logger, _ := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
	if _, err := Init(nc, vlconfig.AppConfig{}, nil, nil, nil, nil, logger,
		testSignals(), make(chan streamer.StreamerRef, 1), kv, nil, StreamerFuncs{}, store, nil); err != nil {
		t.Fatalf("vlapi init: %v", err)
	}

	set := func(expires int64, signIn bool) *platformauth.Status {
		t.Helper()
		st, err := Request[setLoginRequest, platformauth.Status](nc, "platformlogin.set", setLoginRequest{
			Platform: "soop",
			Cookies: []platformauth.Cookie{{
				Name: "AuthTicket", Value: "ticket", Domain: ".sooplive.com", Path: "/",
				Secure: true, HTTPOnly: true, Expires: expires,
			}},
			SignIn: signIn,
		})
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		return st
	}

	if st := set(0, true); st.ExpiresHint != 0 || !st.Healthy {
		t.Fatalf("sign-in: %+v", st)
	}
	// The desktop's date, as a refresh captures it.
	if st := set(time.Now().Add(30*24*time.Hour).Unix(), false); st.ExpiresHint != 0 || !st.Healthy {
		t.Fatalf("refresh showed the app's date as the login's expiry: %+v", st)
	}
	// A date that has passed (the desktop was closed past it, then refreshed
	// once more before the platform's page dropped it) must not expire a login
	// the platform never dated.
	if st := set(time.Now().Add(-time.Hour).Unix(), false); st.ExpiresHint != 0 || !st.Healthy {
		t.Fatalf("a passed app date expired the login: %+v", st)
	}
	// Signing in again over the dated webview session is still the same cookie.
	if st := set(time.Now().Add(30*24*time.Hour).Unix(), true); st.ExpiresHint != 0 || !st.Healthy {
		t.Fatalf("sign-in over the dated session showed the app's date: %+v", st)
	}

	stored, ok := store.Get("soop")
	if !ok || len(stored.Cookies) != 1 || stored.Cookies[0].Expires != 0 {
		t.Fatalf("stored jar: %+v", stored.Cookies)
	}
}
