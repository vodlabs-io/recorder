package vlcli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/follows"
)

func TestPickFollows(t *testing.T) {
	list := importList{Accounts: []followedAccount{
		{Account: follows.Account{Username: "amy"}},
		{Account: follows.Account{Username: "bob"}, Tracked: true},
		{Account: follows.Account{Username: "cat"}},
		{Account: follows.Account{Username: "dan"}},
	}}
	for _, tc := range []struct {
		name  string
		names []string
		first int
		want  []string
		error string
	}{
		{name: "all skips the tracked ones", want: []string{"amy", "cat", "dan"}},
		{name: "the first few skip them too", first: 2, want: []string{"amy", "cat"}},
		{name: "more than there are", first: 9, want: []string{"amy", "cat", "dan"}},
		{name: "by name, each once", names: []string{"@Dan", "amy", "dan"}, want: []string{"dan", "amy"}},
		{name: "a tracked one by name", names: []string{"bob"}},
		{name: "someone not followed", names: []string{"amy", "zed"}, error: "you don't follow zed"},
	} {
		got, err := pickFollows(list, tc.names, tc.first)
		if tc.error != "" {
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.error)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v %v, want %v", tc.name, got, err, tc.want)
		}
	}
}
