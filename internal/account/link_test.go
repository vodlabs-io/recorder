package account

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
)

type fakeCloud struct {
	mu      sync.Mutex
	linked  bool
	email   string
	calls   []string
	codeErr error
}

func (f *fakeCloud) DoSigned(_ context.Context, method, endpoint, _ string, body []byte, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+endpoint)
	set := func(v any) error {
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	switch endpoint {
	case linkStatusEndpoint:
		return set(map[string]any{"linked": f.linked, "email": f.email})
	case linkCodeEndpoint:
		if f.codeErr != nil {
			return f.codeErr
		}
		var req map[string]string
		if json.Unmarshal(body, &req) != nil {
			return errors.New("bad body")
		}
		return set(map[string]any{"code": "ABCD-1234", "url": "https://dashboard.example/link?code=ABCD-1234", "expires_in": 60})
	case linkSignoutEndpoint:
		f.linked, f.email = false, ""
		return nil
	}
	return errors.New("unexpected " + endpoint)
}

func (f *fakeCloud) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeCloud) confirm(email string) {
	f.mu.Lock()
	f.linked, f.email = true, email
	f.mu.Unlock()
}

type fakeKV struct {
	mu   sync.Mutex
	last string
	puts int
}

func (k *fakeKV) PutString(_ context.Context, key, value string) (uint64, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key != KVKey {
		return 0, errors.New("wrong key")
	}
	k.last, k.puts = value, k.puts+1
	return uint64(k.puts), nil
}

func (k *fakeKV) value() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.last
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSignInAndOut(t *testing.T) {
	ctx := context.Background()
	fc, kv := &fakeCloud{}, &fakeKV{}
	path := filepath.Join(t.TempDir(), "account.json")
	l := New(fc, kv, path, nil)
	l.pollEvery = 5 * time.Millisecond
	changes := make(chan State, 4)
	l.OnChange(func(s State) { changes <- s })

	l.Init(ctx)
	if kv.value() != `{"linked":false}` {
		t.Fatalf("published %q", kv.value())
	}
	if n := fc.callCount(); n != 0 {
		t.Fatalf("an unlinked Recorder called the cloud %d times at startup", n)
	}

	started, err := l.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if started.Code != "ABCD-1234" || started.URL == "" {
		t.Fatalf("started %+v", started)
	}
	fc.confirm("someone@example.com")
	if got := <-changes; !got.Linked || got.Email != "someone@example.com" {
		t.Fatalf("change %+v", got)
	}
	waitFor(t, "the linked state in the KV", func() bool { return kv.value() == `{"linked":true,"email":"someone@example.com"}` })
	if !l.Linked() {
		t.Fatal("not linked")
	}

	if _, err := l.Start(ctx); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("second Start: %v", err)
	}

	if err := l.Signout(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-changes; got.Linked {
		t.Fatalf("after sign-out %+v", got)
	}
	if l.Linked() || kv.value() != `{"linked":false}` {
		t.Fatal("still linked after sign-out")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link file outlived the sign-out: %v", err)
	}
}

func TestStartReportsTheCloudsRefusal(t *testing.T) {
	fc := &fakeCloud{codeErr: &cloud.APIError{Status: 409, Code: "already_linked"}}
	l := New(fc, &fakeKV{}, "", nil)
	if _, err := l.Start(context.Background()); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("err = %v", err)
	}
}

func TestInitOfflinePublishesUnlinked(t *testing.T) {
	kv := &fakeKV{}
	l := New(offline{}, kv, "", nil)
	l.Init(context.Background())
	if kv.value() != `{"linked":false}` || l.Linked() {
		t.Fatalf("published %q", kv.value())
	}
	if _, err := l.Status(context.Background(), true); err == nil {
		t.Fatal("refresh succeeded offline")
	}
}

type offline struct{}

func (offline) DoSigned(context.Context, string, string, string, []byte, any) error {
	return errors.New("offline")
}

// A linked Recorder comes back linked after a restart, offline too, and
// learns at startup when the user unlinked it on their account page.
func TestTheLinkOutlivesARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "account.json")
	fc := &fakeCloud{}
	fc.confirm("someone@example.com")
	first := New(fc, &fakeKV{}, path, nil)
	if _, err := first.Status(ctx, true); err != nil {
		t.Fatal(err)
	}

	kv := &fakeKV{}
	again := New(offline{}, kv, path, nil)
	again.Init(ctx)
	if !again.Linked() {
		t.Fatal("forgot the link while offline")
	}
	if kv.value() != `{"linked":true,"email":"someone@example.com"}` {
		t.Fatalf("published %q", kv.value())
	}

	fc.mu.Lock()
	fc.linked, fc.email = false, ""
	fc.mu.Unlock()
	third := New(fc, &fakeKV{}, path, nil)
	third.Init(ctx)
	if third.Linked() {
		t.Fatal("still linked after the account page unlinked it")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link file outlived the unlink: %v", err)
	}
}
