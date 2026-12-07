package vlconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/knadh/koanf/parsers/toml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

func TestDefaults(t *testing.T) {
	for _, tc := range []struct {
		container string
		mode      string
		autoStart bool
		download  string
	}{
		{"", "file", true, ""},
		{"1", "console", false, ContainerDownloadDir},
	} {
		t.Setenv("VLREC_CONTAINER", tc.container)
		d := Defaults()
		if got := d["logger"].(map[string]any)["mode"]; got != tc.mode {
			t.Errorf("container=%q: logger.mode = %v, want %s", tc.container, got, tc.mode)
		}
		if got := d["daemon"].(map[string]any)["auto_start"]; got != tc.autoStart {
			t.Errorf("container=%q: daemon.auto_start = %v, want %v", tc.container, got, tc.autoStart)
		}
		if got := DefaultDownloadDir(); tc.download != "" && got != tc.download {
			t.Errorf("container=%q: DefaultDownloadDir() = %q, want %q", tc.container, got, tc.download)
		} else if tc.download == "" && got == ContainerDownloadDir {
			t.Errorf("host install defaults to %s", ContainerDownloadDir)
		}
	}
}

// A computer that sleeps mid-recording misses the stream, so recording keeps
// it awake unless the user turns that off, existing installs included.
func TestKeepAwakeIsOnByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, defaultConfigToml, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, load := range map[string]func(*koanf.Koanf) error{
		"Defaults":            func(k *koanf.Koanf) error { return k.Load(confmap.Provider(Defaults(), "."), nil) },
		"default_config.toml": func(k *koanf.Koanf) error { return k.Load(file.Provider(path), toml.Parser()) },
	} {
		k := koanf.New(".")
		if err := load(k); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var cfg AppConfig
		if err := k.Unmarshal("", &cfg); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !cfg.Session.KeepAwake {
			t.Errorf("%s leaves session.keep_awake off", name)
		}
	}
}
