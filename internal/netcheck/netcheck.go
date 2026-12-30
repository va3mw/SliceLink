// Package netcheck tells whether this PC can reach the internet, by opening a
// secure connection to well-known sites. No page is requested. The certificate
// check means a hotel or airport sign-in page does not count as internet.
package netcheck

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// Sites are the servers tried. One answer is enough.
var Sites = []string{"google.com:443", "cnn.com:443", "cloudflare.com:443"}

const (
	Unknown = "unknown"
	Up      = "up"
	Down    = "down"

	whenUp   = 30 * time.Second
	whenDown = 5 * time.Second
	timeout  = 5 * time.Second
)

type Monitor struct {
	sites []string
	dial  func(ctx context.Context, addr string) error
	next  int

	mu    sync.Mutex
	state string
}

func New() *Monitor { return &Monitor{sites: Sites, dial: dialTLS, state: Unknown} }

func dialTLS(ctx context.Context, addr string) error {
	c, err := (&tls.Dialer{NetDialer: &net.Dialer{}}).DialContext(ctx, "tcp", addr)
	if err == nil {
		c.Close()
	}
	return err
}

func (m *Monitor) State() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Run checks until ctx ends and calls changed after each change of state.
func (m *Monitor) Run(ctx context.Context, changed func(state string)) {
	for {
		state, wait := Down, whenDown
		if m.online(ctx) {
			state, wait = Up, whenUp
		}
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		was := m.state
		m.state = state
		m.mu.Unlock()
		if was != state {
			changed(state)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// online asks one site, a different one each time, and only if that fails asks
// all of them.
func (m *Monitor) online(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*timeout)
	defer cancel()
	first := m.sites[m.next%len(m.sites)]
	m.next++
	one, stop := context.WithTimeout(ctx, timeout)
	err := m.dial(one, first)
	stop()
	if err == nil {
		return true
	}
	res := make(chan error, len(m.sites))
	for _, s := range m.sites {
		go func() { res <- m.dial(ctx, s) }()
	}
	for range m.sites {
		if <-res == nil {
			return true
		}
	}
	return false
}
