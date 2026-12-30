package firewall

import "testing"

func TestEvaluate(t *testing.T) {
	const app = `C:\Program Files\SliceLink\SliceLink.exe`
	t.Setenv("SL_TEST_DIR", `C:\Program Files`)
	allow := Rule{App: `c:\program files\slicelink\SLICELINK.EXE`, Allow: true, Protocol: anyProtocol, Networks: Private}
	block := Rule{App: app, Protocol: tcp, Ports: "*", Networks: Private | Public}
	on := func(network int, r ...Rule) Policy { return Policy{Network: network, On: true, Rules: r} }
	managed := on(Private)
	managed.Managed = true
	with := func(r Rule, f func(*Rule)) Rule { f(&r); return r }
	for name, c := range map[string]struct {
		p           Policy
		state       string
		fix, public bool
	}{
		"unknown network":         {on(0, block), Unknown, false, false},
		"firewall off":            {Policy{Network: Private, Rules: []Rule{block}}, Off, false, false},
		"block all":               {Policy{Network: Private, On: true, BlockAll: true, Rules: []Rule{allow}}, BlockAll, false, false},
		"no rule":                 {on(Private), Missing, true, false},
		"allowed":                 {on(Private, allow), Allowed, false, false},
		"block beats allow":       {on(Private, allow, block), Blocked, true, false},
		"block elsewhere":         {on(Private, allow, with(block, func(r *Rule) { r.Networks = Public })), Allowed, false, false},
		"allowed only on private": {on(Public, allow), Missing, false, true},
		"another program":         {on(Private, with(allow, func(r *Rule) { r.App = `C:\other.exe` })), Missing, true, false},
		"another program blocked": {on(Private, allow, with(block, func(r *Rule) { r.App = `C:\other.exe` })), Allowed, false, false},
		"UDP only":                {on(Private, with(allow, func(r *Rule) { r.Protocol = 17 })), Missing, true, false},
		"port rule":               {on(Private, Rule{Allow: true, Protocol: tcp, Ports: "80, 4990-5000", Networks: Private}), Allowed, false, false},
		"port rule misses one":    {on(Private, Rule{Allow: true, Protocol: tcp, Ports: "4992", Networks: Private}), Missing, true, false},
		"limited rule":            {on(Private, Rule{Allow: true, Limited: true, Protocol: tcp, Networks: Private}), Missing, true, false},
		"path with a variable":    {on(Private, with(allow, func(r *Rule) { r.App = `%SL_TEST_DIR%\SliceLink\SliceLink.exe` })), Allowed, false, false},
		"managed":                 {managed, Missing, false, false},
		"domain":                  {on(Domain), Missing, false, false},
	} {
		got := Evaluate(c.p, app, []int{4992, 4995})
		if got.State != c.state || got.CanFix != c.fix || got.Public != c.public {
			t.Errorf("%s: %+v", name, got)
		}
		if quiet := c.state == Unknown || c.state == Off || c.state == Allowed; quiet != (got.Message == "") {
			t.Errorf("%s: message %q", name, got.Message)
		}
	}
}
