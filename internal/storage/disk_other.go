//go:build !(linux || darwin || freebsd || netbsd || openbsd || windows)

package storage

import "errors"

func diskUsage(string) (total, free uint64, err error) {
	return 0, 0, errors.New("the free space cannot be read on this system")
}
