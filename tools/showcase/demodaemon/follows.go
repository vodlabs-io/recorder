package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/vodlabs-io/recorder/internal/follows"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// followsPage is how many accounts a page of a demo follow list holds.
const followsPage = 100

// followsReader serves the dataset's follow lists. It implements
// vlapi.FollowsReader.
type followsReader struct {
	ds *Dataset
	// wait takes a moment for each page, as a platform does.
	wait bool
}

func (r *followsReader) Read(ctx context.Context, platform, page string) (follows.Page, error) {
	list, ok := r.ds.Follows[platform]
	if !ok {
		return follows.Page{}, follows.ErrNotSupported
	}
	at := 0
	if page != "" {
		n, err := strconv.Atoi(page)
		if err != nil || n < 0 || n > len(list) {
			return follows.Page{}, follows.ErrBadPage
		}
		at = n
	}
	if r.wait {
		select {
		case <-ctx.Done():
			return follows.Page{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	end := min(at+followsPage, len(list))
	res := follows.Page{Accounts: list[at:end]}
	if end < len(list) {
		res.Next = strconv.Itoa(end)
	}
	return res, nil
}

// offerFollows gives the platforms with a follow list in the dataset a recipe,
// which is what makes the app offer the import. It is never run: followsReader
// answers instead.
func offerFollows(ds *Dataset) {
	list := vlconfig.Platforms()
	for i, p := range list {
		if _, ok := ds.Follows[p.Name]; ok && p.Login != nil && len(p.Login.CookieDomains) > 0 {
			list[i].Follows = fmt.Appendf(nil,
				`{"v":1,"lists":[{"url":"https://%s/","items":"demo","username":"demo"}]}`, p.Login.CookieDomains[0])
		}
	}
	vlconfig.SetPlatforms(list)
}
