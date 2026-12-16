//go:build linux || darwin || freebsd || netbsd || openbsd

package storage

import "syscall"

// diskUsage reads the size and the free space of the file system that holds path.
func diskUsage(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	// The field types differ between systems; the block size is never negative.
	bs := uint64(st.Bsize)
	return uint64(st.Blocks) * bs, uint64(st.Bavail) * bs, nil
}
