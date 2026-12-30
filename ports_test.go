package main

import (
	"path/filepath"
	"testing"

	"github.com/va3mw/SliceLink/internal/config"
)

func TestFurtherClientsGetPortsAwayFrom4992(t *testing.T) {
	a := &App{cfg: config.LoadFrom(filepath.Join(t.TempDir(), "config.json"))}
	last := extraPort - 1
	for _, name := range []string{"Second", "Third"} {
		p := a.SuggestPort()
		if p.Port <= last || p.Port >= extraPort+200 {
			t.Fatalf("suggested %d after %d", p.Port, last)
		}
		last = p.Port
		if err := a.cfg.Update(func(c *config.Config) { c.Ports = append(c.Ports, config.Port{Name: name, Port: p.Port}) }); err != nil {
			t.Fatal(err)
		}
	}
}
