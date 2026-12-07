package processing

import (
	"bytes"
	"strings"
	"testing"
)

// TestFilterCountsNonMonotonicDTS keeps the first few timestamp complaints in
// the log, counts all of them, and keeps the first for the error report.
func TestFilterCountsNonMonotonicDTS(t *testing.T) {
	var log bytes.Buffer
	fw := &filterWriter{w: &log}
	line := "[vost#0:0/copy @ 0x6000012a4000] Non-monotonic DTS; previous: 47304000, current: 1800; changing to 47304001.\n"
	for range 10 {
		fw.Write([]byte(line))
	}
	fw.Write([]byte("frame= 100 fps=0.0 q=-1.0 size=1kB\n"))
	fw.flush()

	if fw.nonMonotonic != 10 {
		t.Errorf("nonMonotonic = %d, want 10", fw.nonMonotonic)
	}
	if got := strings.Count(log.String(), "Non-monotonic DTS"); got != nonMonotonicKept {
		t.Errorf("log kept %d timestamp lines, want %d", got, nonMonotonicKept)
	}
	if want := "[vost#0:0/copy] Non-monotonic DTS; previous: 47304000, current: 1800; changing to 47304001."; fw.firstNonMono != want {
		t.Errorf("firstNonMono = %q, want %q", fw.firstNonMono, want)
	}
	if fw.said != "" {
		t.Errorf("said = %q: a timestamp fix-up is not a complaint", fw.said)
	}
}
