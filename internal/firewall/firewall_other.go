//go:build !windows

package firewall

import (
	"errors"
	"net/netip"
)

// Read finds nothing to check: SliceLink is a Windows program.
func Read(netip.Addr) (Policy, error) { return Policy{}, nil }

// Allow is only for Windows.
func Allow(string) error { return errors.New("only available on Windows") }
