// Package retention decides which VODs automatic cleanup deletes, and keeps
// what the user marked: favorites, protection rules at platform, Streamer and
// VOD level, and a journal and history of every deletion.
//
// Cleanup only ever deletes whole, Ready, unprotected VODs in the Download and
// Archive folders. The planner (plan.go) is a pure function shared by real
// runs, previews and forecasts, so a preview is the run it predicts.
package retention

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// Lower bounds on the three policies. The free-space floor must sit above the
// 2 GiB start floor, or recording stops before cleanup has anything to do.
const (
	MinMaxAge     = time.Hour
	MinMaxStorage = int64(1) << 30
	MinFreeFloor  = int64(5) << 30
)

const day = 24 * time.Hour

// Policy is the parsed [retention] section. A zero limit is off.
type Policy struct {
	Enabled       bool
	MaxAge        time.Duration
	MaxStorage    int64
	MinFree       int64
	KeepFavorites bool
	Notify        bool
}

// Active reports whether cleanup is on and has at least one policy to apply.
func (p Policy) Active() bool {
	return p.Enabled && p.HasLimits()
}

// HasLimits reports whether any of the three policies is set, on or off.
func (p Policy) HasLimits() bool {
	return p.MaxAge > 0 || p.MaxStorage > 0 || p.MinFree > 0
}

// ParsePolicy parses and validates a [retention] section.
func ParsePolicy(c vlconfig.RetentionConfig) (Policy, error) {
	p := Policy{Enabled: c.Enabled, KeepFavorites: c.KeepFavorites, Notify: c.Notify}
	var err error
	if p.MaxAge, err = ParseAge(c.MaxAge); err != nil {
		return Policy{}, fmt.Errorf("max_age: %w", err)
	}
	if p.MaxStorage, err = ParseSize(c.MaxStorage); err != nil {
		return Policy{}, fmt.Errorf("max_storage: %w", err)
	}
	if p.MinFree, err = ParseSize(c.MinFreeSpace); err != nil {
		return Policy{}, fmt.Errorf("min_free_space: %w", err)
	}
	switch {
	case p.MaxAge > 0 && p.MaxAge < MinMaxAge:
		return Policy{}, fmt.Errorf("max_age must be at least 1 hour")
	case p.MaxStorage > 0 && p.MaxStorage < MinMaxStorage:
		return Policy{}, fmt.Errorf("max_storage must be at least 1 GB")
	case p.MinFree > 0 && p.MinFree < MinFreeFloor:
		return Policy{}, fmt.Errorf("min_free_space must be at least 5 GB")
	}
	return p, nil
}

// Config renders the policy back into its [retention] spelling.
func (p Policy) Config() vlconfig.RetentionConfig {
	return vlconfig.RetentionConfig{
		Enabled:       p.Enabled,
		MaxAge:        FormatAge(p.MaxAge),
		MaxStorage:    FormatSize(p.MaxStorage),
		MinFreeSpace:  FormatSize(p.MinFree),
		KeepFavorites: p.KeepFavorites,
		Notify:        p.Notify,
	}
}

// ParseAge parses an age: a number with h, d or w ("36h", "30d", "2w"), or
// any Go duration. Empty, "off" and "0" are off.
func ParseAge(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "off" || s == "0" {
		return 0, nil
	}
	unit := map[byte]time.Duration{'d': day, 'w': 7 * day}
	if mult, ok := unit[s[len(s)-1]]; ok {
		n, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-1]), 64)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid age %q (use e.g. 30d, 2w or 36h)", raw)
		}
		return time.Duration(n * float64(mult)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid age %q (use e.g. 30d, 2w or 36h)", raw)
	}
	return d, nil
}

// FormatAge renders an age in the largest unit that holds it exactly.
func FormatAge(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d%(7*day) == 0:
		return fmt.Sprintf("%dw", d/(7*day))
	case d%day == 0:
		return fmt.Sprintf("%dd", d/day)
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return d.String()
}

// ParseSize parses a size such as "500GiB" or "500GB". Empty, "off" and "0"
// are off. SI units are taken as written; the app writes GiB.
func ParseSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "off") || s == "0" {
		return 0, nil
	}
	n, err := humanize.ParseBytes(s)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("invalid size %q (use e.g. 500GiB)", raw)
	}
	return int64(n), nil
}

// FormatSize renders a size in whole GiB when it is one, else in bytes.
func FormatSize(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n%(1<<30) == 0:
		return fmt.Sprintf("%dGiB", n>>30)
	case n%(1<<20) == 0:
		return fmt.Sprintf("%dMiB", n>>20)
	}
	return strconv.FormatInt(n, 10)
}

// HumanBytes renders a size the way the app does: binary multiples labelled
// KB, MB, GB, TB, so a number in a reason reads the same as on screen.
func HumanBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if v >= 10 || i == 0 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// HumanAge renders an age for a reason: "30 days", "36 hours".
func HumanAge(d time.Duration) string {
	if d%day == 0 {
		n := int(d / day)
		if n == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", n)
	}
	n := int(d.Round(time.Hour) / time.Hour)
	if n == 1 {
		return "1 hour"
	}
	return fmt.Sprintf("%d hours", n)
}
