package vlcli

import (
	"bufio"
	"strings"
	"testing"
)

func TestReadLineKeepsSpaces(t *testing.T) {
	for in, want := range map[string]string{
		" pass word \r\nnext": " pass word ",
		"secret\n":            "secret",
		"no newline":          "no newline",
		"":                    "",
		"\n":                  "",
	} {
		got, err := readLine(bufio.NewReader(strings.NewReader(in)))
		if err != nil || got != want {
			t.Errorf("readLine(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
