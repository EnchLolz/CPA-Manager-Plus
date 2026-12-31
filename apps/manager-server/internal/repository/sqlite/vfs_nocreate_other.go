//go:build !linux

package sqlite

// DisallowCreateForDatabase is a no-op outside Linux where the SQLite unix VFS
// open hook is not installed. Callers treat enforced=false as disallowing
// cross-UID root direct opens.
func DisallowCreateForDatabase(_ string) (release func(), enforced bool) {
	return func() {}, false
}
