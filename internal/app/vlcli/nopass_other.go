//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly || windows)

package vlcli

import (
	"errors"
	"os"
)

func noEcho(*os.File) (func(), error) {
	return nil, errors.New("can't hide typing in this terminal")
}
