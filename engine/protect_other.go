//go:build !windows

package engine

// Outside Windows (only for building the engine elsewhere) secrets are kept as they are.
func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
