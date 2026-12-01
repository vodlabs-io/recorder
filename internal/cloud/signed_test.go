package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nats-io/nkeys"
)

func TestDoSignedSignsAndDecodes(t *testing.T) {
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	pub, _ := kp.PublicKey()

	var verifyErr error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		signed := strings.Join([]string{
			r.Method, r.URL.Path, r.URL.Query().Encode(), hex.EncodeToString(sum[:]),
			r.Header.Get("Content-Type"), r.Header.Get("X-Timestamp"),
			r.Header.Get("X-Client-Version"), r.Header.Get("X-Client-ID"),
			r.Header.Get("X-Nonce"),
		}, "\n")
		sig, _ := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Signature"))
		verifyErr = kp.Verify([]byte(signed), sig)
		switch r.URL.Path {
		case "/api/v1/share/sync":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"generation":3}`))
		default:
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"error":"stale_generation","message":"newer","generation":9}`))
		}
	}))
	defer srv.Close()
	prev := apiBaseURL
	apiBaseURL = srv.URL
	defer func() { apiBaseURL = prev }()

	c := reregisterTestClient(t)
	c.nkeySeed, c.clientID, c.httpClient = string(seed), pub, srv.Client()

	var out struct{ Generation int64 }
	if err := c.DoSigned(context.Background(), http.MethodPost, "/api/v1/share/sync?x=1", "application/json",
		[]byte(`{"sharing":true}`), &out); err != nil {
		t.Fatal(err)
	}
	if verifyErr != nil {
		t.Fatalf("signature: %v", verifyErr)
	}
	if out.Generation != 3 {
		t.Fatalf("decoded %+v", out)
	}

	err := c.DoSigned(context.Background(), http.MethodPost, "/api/v1/other", "application/json", []byte(`{}`), nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Code != "stale_generation" ||
		!strings.Contains(string(apiErr.Body), `"generation":9`) {
		t.Fatalf("err = %#v", err)
	}
}

func TestDoSignedNeedsARegisteredRecorder(t *testing.T) {
	c := reregisterTestClient(t)
	c.clientID = ""
	if err := c.DoSigned(context.Background(), http.MethodGet, "/api/v1/link/status", "", nil, nil); err == nil {
		t.Fatal("signed a request with no identity")
	}
}
