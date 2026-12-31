//go:build !linux

package sqlite

// fs.protected_regular and the unix VFS syscall override are Linux-specific.
func platformVFSReady() error { return nil }
