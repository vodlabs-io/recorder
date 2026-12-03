package vodindex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
)

// OriginDownload is the origin a Download writes for a VOD it imported from
// a Sharer (internal/download).
const OriginDownload = "download"

// Origin is vod.json's "origin": where a VOD that wasn't recorded here came
// from. A VOD recorded here has none.
type Origin struct {
	Kind string `json:"kind"`
	// SharedVOD is the Shared VOD's id, for a download.
	SharedVOD string `json:"shared_vod,omitempty"`
	// ImportedAt is when the VOD arrived. Retention ages an imported VOD
	// from it, not from the Broadcast.
	ImportedAt time.Time `json:"imported_at,omitzero"`
}

// readManifest reads dir/vod.json once for the manifest and its origin.
func readManifest(dir string) (recording.Manifest, Origin, error) {
	var m recording.Manifest
	var o struct {
		Origin Origin `json:"origin"`
	}
	data, err := os.ReadFile(filepath.Join(dir, recording.ManifestName))
	if err != nil {
		return m, Origin{}, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, Origin{}, fmt.Errorf("parse %s: %w", recording.ManifestName, err)
	}
	// An origin that can't be read is no origin; the manifest still stands.
	_ = json.Unmarshal(data, &o)
	return m, o.Origin, nil
}
