package vlapi

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/vodlabs-io/recorder/internal/sharing"
)

// fakeSharing records the exclusions it is given, one entry a call.
type fakeSharing struct {
	SharingController
	vods     []sharing.VODShare
	excluded [][]sharing.Exclusion
	included [][]sharing.Exclusion
}

func (f *fakeSharing) Status(vods bool) (sharing.Status, []sharing.VODShare) {
	if !vods {
		return sharing.Status{}, nil
	}
	return sharing.Status{}, f.vods
}

func (f *fakeSharing) Exclude(es ...sharing.Exclusion) error {
	f.excluded = append(f.excluded, es)
	return nil
}

func (f *fakeSharing) Include(es ...sharing.Exclusion) error {
	f.included = append(f.included, es)
	return nil
}

func TestShareExcludeTakesOneOrSeveral(t *testing.T) {
	ctl := &fakeSharing{}
	s := &Service{sharingCtl: ctl}
	one := sharing.Exclusion{Kind: sharing.ExcludeStreamer, Platform: "twitch", Username: "someone"}
	two := []sharing.Exclusion{
		{Kind: sharing.ExcludeVOD, SessionID: "a"},
		{Kind: sharing.ExcludeVOD, SessionID: "b"},
	}

	for _, body := range []any{one, ShareRulesRequest{Exclusions: two}} {
		req := jsonRequest(t, body)
		s.handleShareExclude(req)
		replyData(t, req, nil)
		req = jsonRequest(t, body)
		s.handleShareInclude(req)
		replyData(t, req, nil)
	}
	want := [][]sharing.Exclusion{{one}, two}
	if !reflect.DeepEqual(ctl.excluded, want) {
		t.Errorf("excluded %+v, want %+v", ctl.excluded, want)
	}
	if !reflect.DeepEqual(ctl.included, want) {
		t.Errorf("included %+v, want %+v", ctl.included, want)
	}
}

func TestShareStatusPagesTheVODs(t *testing.T) {
	total := 2*shareVODsPage + 3
	ctl := &fakeSharing{}
	for i := range total {
		ctl.vods = append(ctl.vods, sharing.VODShare{Dir: fmt.Sprint(i)})
	}
	s := &Service{sharingCtl: ctl}

	var got []sharing.VODShare
	for range 10 {
		req := jsonRequest(t, ShareStatusRequest{VODs: true, Offset: len(got)})
		s.handleShareStatus(req)
		var page ShareStatus
		replyData(t, req, &page)
		if page.VODsTotal != total {
			t.Fatalf("total %d, want %d", page.VODsTotal, total)
		}
		if len(page.VODs) > shareVODsPage {
			t.Fatalf("a page of %d VODs", len(page.VODs))
		}
		if len(page.VODs) == 0 {
			break
		}
		got = append(got, page.VODs...)
	}
	if !reflect.DeepEqual(got, ctl.vods) {
		t.Fatalf("paged %d VODs, want %d in order", len(got), total)
	}

	req := jsonRequest(t, ShareStatusRequest{})
	s.handleShareStatus(req)
	var glance ShareStatus
	replyData(t, req, &glance)
	if glance.VODs != nil || glance.VODsTotal != 0 {
		t.Fatalf("VODs nobody asked for: %+v", glance)
	}
}
