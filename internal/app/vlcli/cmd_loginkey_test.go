package vlcli

import (
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

func TestLoginKeySummary(t *testing.T) {
	place := func(chosen bool, kept, file string) platformauth.KeyPlace {
		return platformauth.KeyPlace{FileChosen: chosen, Kept: kept, File: file}
	}
	for _, tc := range []struct {
		st   vlapi.LoginKeyState
		want []string
	}{
		{vlapi.LoginKeyState{}, []string{"Login key: auto", "No platform logins stored"}},
		{vlapi.LoginKeyState{KeyPlace: place(false, "keychain", "")}, []string{"Login key: auto", "in the system keychain"}},
		{vlapi.LoginKeyState{KeyPlace: place(false, "machine", "")}, []string{"Login key: auto", "machine's ID", "vod config login-key file"}},
		{vlapi.LoginKeyState{KeyPlace: place(true, "file", "/c/cookies.key")}, []string{"Login key: file", "/c/cookies.key"}},
		{vlapi.LoginKeyState{KeyPlace: place(true, "keychain", ""), Pending: "they are locked"}, []string{"Login key: file", "didn't move: they are locked"}},
	} {
		got := loginKeySummary(tc.st)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%+v: %q lacks %q", tc.st, got, want)
			}
		}
	}
}
