// Package firewall checks whether Windows Firewall lets other devices connect
// to this program, and adds a rule that does. Reading needs no special rights;
// adding a rule needs an administrator.
package firewall

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// States of the firewall for this program.
const (
	Unknown  = "unknown"   // could not be checked
	Off      = "off"       // the firewall is off on this network
	Allowed  = "allowed"   //
	Missing  = "missing"   // nothing lets the program accept connections
	Blocked  = "blocked"   // a rule blocks the program
	BlockAll = "block all" // Windows is set to refuse every incoming connection
)

// Network types, as Windows Firewall numbers them.
const (
	Domain  = 1
	Private = 2
	Public  = 4
)

// Protocols as numbered in firewall rules.
const (
	tcp         = 6
	anyProtocol = 256
)

// Status is the result of a check. Message is empty if nothing needs doing.
type Status struct {
	State   string `json:"state"`
	Network string `json:"network"` // private, public, domain or ""
	Message string `json:"message"`
	CanFix  bool   `json:"can_fix"` // Allow would solve it
	Public  bool   `json:"public"`  // the network's type has to be changed first
}

// Rule is an enabled rule for incoming connections.
type Rule struct {
	App      string // "" = any program
	Limited  bool   // only for a Windows service, a Store app, or some users, adapters or addresses
	Allow    bool
	Protocol int
	Ports    string // "" or "*" = all, else such as "80,4990-4999"
	Networks int    // sum of the network types it is for
}

// Policy is what was read from Windows.
type Policy struct {
	Network  int // type of the network in use; 0 = not known
	On       bool
	BlockAll bool
	Managed  bool // an organization's policy overrides rules made here
	Rules    []Rule
}

var envVar = regexp.MustCompile(`%([^%]+)%`)

func (r Rule) isFor(app string) bool {
	path := envVar.ReplaceAllStringFunc(r.App, func(v string) string { return os.Getenv(v[1 : len(v)-1]) })
	return strings.EqualFold(path, app)
}

func (r Rule) covers(network, port int) bool {
	if r.Networks&network == 0 || r.Protocol != anyProtocol && r.Protocol != tcp {
		return false
	}
	if r.Ports == "" || r.Ports == "*" {
		return true
	}
	for _, part := range strings.Split(r.Ports, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		if !isRange {
			hi = lo
		}
		from, err1 := strconv.Atoi(lo)
		to, err2 := strconv.Atoi(hi)
		if err1 == nil && err2 == nil && port >= from && port <= to {
			return true
		}
	}
	return false
}

// Evaluate says whether app can accept TCP connections on all ports.
func Evaluate(p Policy, app string, ports []int) Status {
	s := Status{Network: map[int]string{Domain: "domain", Private: "private", Public: "public"}[p.Network]}
	switch {
	case s.Network == "":
		s.State = Unknown
		return s
	case !p.On:
		s.State = Off
		return s
	case p.BlockAll:
		s.State = BlockAll
		s.Message = "Windows Firewall is set to block all incoming connections, so nothing can connect. Turn that off in Windows Security > Firewall & network protection."
		return s
	}
	s.State = Allowed
	for _, port := range ports {
		allowed := false
		for _, r := range p.Rules {
			if !r.covers(p.Network, port) {
				continue
			}
			if !r.Allow && r.isFor(app) {
				s.State = Blocked // a block wins over any allow
			}
			if r.Allow && !r.Limited && (r.App == "" || r.isFor(app)) {
				allowed = true
			}
		}
		if !allowed && s.State == Allowed {
			s.State = Missing
		}
	}
	if s.State == Allowed {
		return s
	}
	what := "is not set to let devices connect to SliceLink"
	if s.State == Blocked {
		what = "is blocking SliceLink"
	}
	switch {
	case p.Managed || p.Network == Domain:
		s.Message = fmt.Sprintf("Windows Firewall %s. Your organization manages this PC's firewall, so ask them to allow it.", what)
	case p.Network == Public:
		s.Public = true
		s.Message = fmt.Sprintf("Windows Firewall %s, because Windows treats this network as public. If it is your own network, set its type to Private.", what)
	default:
		s.CanFix = true
		s.Message = fmt.Sprintf("Windows Firewall %s.", what)
	}
	return s
}
