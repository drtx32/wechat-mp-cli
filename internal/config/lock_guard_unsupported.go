//go:build !darwin && !linux && !dragonfly && !freebsd && !netbsd && !openbsd && !windows

package config

import (
	"errors"
	"os"
)

func tryStateGuard(_ *os.File) (bool, error) {
	return false, errors.New("safe state locking is not supported on this platform")
}

func unlockStateGuard(_ *os.File) {}
