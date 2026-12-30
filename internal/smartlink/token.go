package smartlink

import (
	"os"

	"github.com/va3mw/SliceLink/internal/config"
)

// TokenStore keeps the refresh token between runs, encrypted for the signed-in
// Windows user (DPAPI). Passwords are never stored.
type TokenStore struct{ Path string }

func (t TokenStore) Load() string {
	b, err := os.ReadFile(t.Path)
	if err != nil {
		return ""
	}
	if b, err = unprotect(b); err != nil {
		return ""
	}
	return string(b)
}

func (t TokenStore) Save(token string) error {
	b, err := protect([]byte(token))
	if err != nil {
		return err
	}
	return config.WriteFile(t.Path, b)
}

func (t TokenStore) Clear() { _ = os.Remove(t.Path) }
