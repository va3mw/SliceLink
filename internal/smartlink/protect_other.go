//go:build !windows

package smartlink

// Other systems rely on the file being readable only by this user (0600).
func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
