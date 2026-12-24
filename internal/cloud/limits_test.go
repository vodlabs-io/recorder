package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// The limits reach the clients from whichever answer carried them last, and
// outlive the ones that carry none.
func TestLimitsArePublished(t *testing.T) {
	t.Setenv(vlconfig.CacheDirEnv, t.TempDir())
	limits := `{"streamers":100,"available":60,"network_used":40,"new_today":12}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		part := ""
		if limits != "" {
			part = `,"limits":` + limits
		}
		if r.URL.Path == heartbeatEndpoint {
			w.Write([]byte(`{"minimum_version":"0.0.1"` + part + `}`))
			return
		}
		exp, _ := json.Marshal(time.Now().Add(time.Hour).Unix())
		w.Write([]byte(`{"user_jwt":"jwt","expires_at":` + string(exp) + part + `}`))
	}))
	defer srv.Close()
	prevAPI := apiBaseURL
	apiBaseURL = srv.URL
	defer func() { apiBaseURL = prevAPI }()

	c, _ := diffClient(t, "[streamers]\ntwitch = [\"new\"]\n")
	_, kv := newTestKV(t)
	c.kv, c.store = kv, vlstate.NewStore(kv)
	c.httpClient = srv.Client()
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	c.nkeySeed = string(seed)
	ctx := context.Background()

	published := func() *Limits {
		t.Helper()
		entry, err := kv.Get(ctx, ServiceStateKey)
		if err != nil {
			t.Fatalf("read %s: %v", ServiceStateKey, err)
		}
		var st serviceState
		if err := json.Unmarshal(entry.Value(), &st); err != nil {
			t.Fatal(err)
		}
		return st.Limits
	}
	want := func(when string, streamers, available, used, newToday int) {
		t.Helper()
		w := &Limits{Streamers: streamers, Available: available, NetworkUsed: used, NewToday: &newToday}
		if got := published(); !reflect.DeepEqual(got, w) {
			t.Errorf("%s: limits = %+v, want %+v", when, got, w)
		}
	}

	if err := c.heartbeat(ctx); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	want("after a heartbeat", 100, 60, 40, 12)

	limits = `{"streamers":100,"available":100,"network_used":0,"new_today":11}`
	if err := c.newSubscription(ctx); err != nil {
		t.Fatalf("newSubscription: %v", err)
	}
	want("after a subscribe", 100, 100, 0, 11)

	limits = ""
	if err := c.heartbeat(ctx); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	c.publishServiceState(ctx, false, "connection refused")
	c.publishSubscribeState(ctx, context.DeadlineExceeded, time.Now())
	c.publishClockSkew(ctx, time.Hour)
	want("after answers without them", 100, 100, 0, 11)
	if st := c.serviceState.Load(); st.Reachable || st.ClockSkewSec != 3600 {
		t.Errorf("state = %+v, want the outage and the clock kept", st)
	}

	limits = `{"streamers":500,"available":500,"network_used":0}`
	if err := c.heartbeat(ctx); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := published(); got == nil || got.Streamers != 500 || got.NewToday != nil {
		t.Errorf("limits = %+v, want 500 and no daily limit", got)
	}
	if st := c.serviceState.Load(); st.Reachable {
		t.Error("the limits made an unreachable service reachable")
	}
}
