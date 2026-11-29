package vlconfig

// RetentionConfig is the [retention] section: the policy automatic cleanup
// applies to VODs in the Download and Archive folders. Sizes and ages are kept
// as typed ("500GiB", "30d"); internal/retention parses and validates them.
// An empty value turns that policy off.
type RetentionConfig struct {
	// Enabled turns automatic cleanup on. Off by default.
	Enabled bool `koanf:"enabled" json:"enabled"`
	// MaxAge deletes VODs recorded longer ago than this, e.g. "30d".
	MaxAge string `koanf:"max_age" json:"max_age"`
	// MaxStorage keeps the VODs in the Download and Archive folders under this
	// total size, e.g. "500GiB", deleting the oldest first.
	MaxStorage string `koanf:"max_storage" json:"max_storage"`
	// MinFreeSpace keeps at least this much free on each Storage root holding
	// the Download folder or an Archive folder, e.g. "50GiB".
	MinFreeSpace string `koanf:"min_free_space" json:"min_free_space"`
	// KeepFavorites makes cleanup treat favorites as protected.
	KeepFavorites bool `koanf:"keep_favorites" json:"keep_favorites"`
	// Notify asks the desktop app to show a notification when cleanup deletes
	// VODs.
	Notify bool `koanf:"notify" json:"notify"`
}

// DefaultRetentionConfig is cleanup off, with favorites kept and notifications
// on for when it is turned on.
func DefaultRetentionConfig() RetentionConfig {
	return RetentionConfig{KeepFavorites: true, Notify: true}
}
