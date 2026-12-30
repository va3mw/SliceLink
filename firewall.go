package main

import (
	"errors"
	"net/netip"
	"os"
	"os/exec"

	"github.com/va3mw/SliceLink/internal/bridge"
	"github.com/va3mw/SliceLink/internal/firewall"
	"github.com/va3mw/SliceLink/internal/logx"
)

// FirewallStatus checks whether Windows Firewall lets clients connect. It
// changes nothing.
func (a *App) FirewallStatus() firewall.Status {
	unknown := firewall.Status{State: firewall.Unknown}
	c := a.cfg.Get()
	exe, err := os.Executable()
	if err != nil {
		return unknown
	}
	ip, err := netip.ParseAddr(a.bridge.Status().IP)
	if err != nil { // gateway off: the address it would use
		if ip, err = bridge.ListenIP(c.ListenIP); err != nil {
			return unknown
		}
	}
	p, err := firewall.Read(ip)
	if err != nil {
		a.log.Log(logx.Debug, "app", "cannot check Windows Firewall: %v", err)
		return unknown
	}
	var ports []int
	for _, x := range c.Ports {
		ports = append(ports, x.Port)
	}
	s := firewall.Evaluate(p, exe, ports)
	if old := a.firewall.Swap(&s); old == nil || *old != s {
		level := logx.Info
		if s.Message != "" {
			level = logx.Warn
		}
		a.log.Log(level, "app", "Windows Firewall: %s (%s network)", s.State, s.Network)
	}
	return s
}

// AllowFirewall adds a rule that lets devices on the local network connect to
// this copy of SliceLink on private networks. Windows asks for permission. It
// returns "" if the user says no.
func (a *App) AllowFirewall() (string, error) {
	err := allowElevated()
	if errors.Is(err, errElevationCancelled) {
		return "", nil
	}
	if err != nil {
		a.log.Log(logx.Error, "app", "cannot add a Windows Firewall rule: %v", err)
		return "", err
	}
	a.log.Log(logx.Info, "app", "added a Windows Firewall rule for private networks")
	return "Windows Firewall now lets devices on your network connect to SliceLink", nil
}

// OpenNetworkSettings shows where Windows sets a network to Private.
func (a *App) OpenNetworkSettings() error {
	return exec.Command("explorer.exe", "ms-settings:network-status").Start()
}
