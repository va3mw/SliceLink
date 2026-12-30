package firewall

import (
	"net/netip"
	"testing"
)

// TestRead reads this PC's settings and changes nothing.
func TestRead(t *testing.T) {
	p, err := Read(netip.MustParseAddr("192.0.2.1")) // not an address of this PC
	if err != nil {
		t.Fatal(err)
	}
	if p.Network != 0 && len(p.Rules) == 0 {
		t.Error("no rules found")
	}
}

// TestNewRule makes a rule without adding it.
func TestNewRule(t *testing.T) {
	err := withCOM(func() error {
		r, err := newRule(`C:\Program Files\SliceLink\SliceLink.exe`)
		if err != nil {
			return err
		}
		defer r.Release()
		on, err := flag(r, "Enabled")
		if !on || number(r, "Action") != actionAllow || number(r, "Direction") != inbound || number(r, "Profiles") != Private ||
			number(r, "Protocol") != anyProtocol || text(r, "RemoteAddresses") != "LocalSubnet" || text(r, "Name") != ruleName {
			t.Errorf("rule: enabled %v, action %d, profiles %d, protocol %d, from %q", on, number(r, "Action"), number(r, "Profiles"), number(r, "Protocol"), text(r, "RemoteAddresses"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
