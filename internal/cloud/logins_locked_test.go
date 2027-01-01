package cloud

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/platformlogin"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// lockableKeyring is a one-key keychain that refuses reads while locked.
type lockableKeyring struct {
	locked atomic.Bool
	value  atomic.Value
}

func (k *lockableKeyring) Get(string, string) (string, error) {
	if k.locked.Load() {
		return "", errors.New("keychain is locked")
	}
	if v, ok := k.value.Load().(string); ok {
		return v, nil
	}
	return "", keyring.ErrNotFound
}

func (k *lockableKeyring) Set(_, _, password string) error {
	k.value.Store(password)
	return nil
}

// A daemon started before the keychain is unlocked publishes its logins once it
// is, without a restart.
func TestPublishLoginsOnceUnlocked(t *testing.T) {
	kr := &lockableKeyring{}
	open := func(path string) *platformauth.Store {
		return platformauth.NewStore(platformauth.WithFilePath(path), platformauth.WithKeyring(kr))
	}
	path := filepath.Join(t.TempDir(), "cookies.json")
	if err := open(path).Set(platformauth.Session{
		Platform: "tiktok",
		Cookies:  []platformauth.Cookie{{Name: "sessionid", Value: "test"}},
	}); err != nil {
		t.Fatal(err)
	}

	logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	_, kv := newTestKV(t)
	kr.locked.Store(true)
	c := &Client{cookies: open(path), kv: kv, logger: logger}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := platformlogin.PublishAll(ctx, kv, c.cookies); !errors.Is(err, platformauth.ErrLocked) {
		t.Fatalf("PublishAll error = %v, want ErrLocked", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.publishLoginsOnceUnlocked(ctx, 5*time.Millisecond)
	}()
	time.Sleep(30 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("stopped waiting while the keychain was locked")
	default:
	}
	if _, err := kv.Get(ctx, platformlogin.Key("tiktok")); err == nil {
		t.Fatal("published a login that can't be read")
	}

	kr.locked.Store(false)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("never noticed the keychain unlocking")
	}
	if _, err := kv.Get(ctx, platformlogin.Key("tiktok")); err != nil {
		t.Errorf("account status not published: %v", err)
	}
}
