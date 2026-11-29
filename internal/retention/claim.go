package retention

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// ClaimFileName marks an Archive folder as cleaned up by one recorder, so two
// recorders sharing a folder never delete each other's VODs.
const ClaimFileName = ".vlrec-cleanup.json"

// Claims older than claimStale no longer hold; ours is refreshed after
// claimRefresh.
const (
	claimStale   = 7 * 24 * time.Hour
	claimRefresh = 24 * time.Hour
)

type claim struct {
	InstallationID string    `json:"installation_id"`
	Computer       string    `json:"computer"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Claim takes or refreshes this recorder's claim on an Archive folder. It
// returns false, with the other computer's name, when another recorder claimed
// the folder recently. A folder it can't write to is reported as unclaimed by
// others: cleanup's own deletes there fail and say why.
func Claim(dir, installationID, computer string, now time.Time) (ok bool, other string) {
	path := filepath.Join(dir, ClaimFileName)
	var c claim
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &c) == nil {
		if c.InstallationID != installationID && now.Sub(c.UpdatedAt) < claimStale {
			if c.Computer == "" {
				c.Computer = "another computer"
			}
			return false, c.Computer
		}
		if c.InstallationID == installationID && now.Sub(c.UpdatedAt) < claimRefresh {
			return true, ""
		}
	}
	b, err := json.Marshal(claim{InstallationID: installationID, Computer: computer, UpdatedAt: now})
	if err != nil {
		return true, ""
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
		}
	}
	return true, ""
}

// Release removes this recorder's claim, when cleanup is turned off.
func Release(dir, installationID string) {
	path := filepath.Join(dir, ClaimFileName)
	var c claim
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &c) == nil && c.InstallationID == installationID {
		_ = os.Remove(path)
	}
}
