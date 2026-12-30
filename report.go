package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/va3mw/SliceLink/internal/firewall"
	"github.com/va3mw/SliceLink/internal/logx"
	"github.com/va3mw/SliceLink/internal/redact"
	"github.com/va3mw/SliceLink/internal/report"
)

const logPrefix = "SliceLink-"

// CheckVersion looks up the latest release. It never installs anything.
func (a *App) CheckVersion() report.Version {
	v := report.Version{Version: version}
	info, err := fetchRelease(releasesAPI)
	if err != nil {
		a.log.Log(logx.Info, "app", "update check: %v", err)
		return v
	}
	v.Latest, v.Newer = info.Version, newerVersion(info.Version, version)
	return v
}

// CreateReport saves a problem report on this PC and opens it. again is the
// user's answer to whether the problem happened again on this version.
func (a *App) CreateReport(again bool) (report.File, error) {
	d := reportData{Status: a.GetStatus(), Firewall: a.FirewallStatus(), Installed: a.Installed(), OwnPublicIP: a.link.PublicIP(),
		User: os.Getenv("USERNAME"), Computer: os.Getenv("COMPUTERNAME")}
	r := d.report(time.Now())
	r.Version, r.Again = a.CheckVersion(), again
	r.Logs, r.Crash = report.ReadLogs(a.log.Dir(), logPrefix, logx.Traffic.String()), report.ReadCrash(a.log.Dir())
	f, err := r.Save()
	if err != nil {
		a.log.Log(logx.Error, "app", "%v", err)
		return f, err
	}
	a.log.Log(logx.Info, "app", "saved a problem report")
	return f, nil
}

type reportData struct {
	Status         Status
	Firewall       firewall.Status
	Installed      bool
	OwnPublicIP    string
	User, Computer string
}

// report describes the settings and status. Everything that comes from the
// settings or the network goes through the redactor.
func (d reportData) report(now time.Time) report.Report {
	s, c := d.Status, d.Status.Config
	r := redact.New()
	for _, ip := range s.LocalIPs {
		r.Address(ip, "this PC")
	}
	r.Address(d.OwnPublicIP, "this site's public address")
	r.Word(c.Email, "email")
	name, _, _ := strings.Cut(c.Email, "@")
	r.Word(name, "email name")
	r.Word(d.User, "user")
	r.Word(d.Computer, "computer name")
	r.Word(s.Link.Callsign, "callsign")
	r.Word(appID, "app ID")
	r.Word(c.RadioSerial, "serial")
	for _, x := range s.Link.Radios {
		r.Address(x.PublicIP, "radio's public address")
		r.Word(x.Serial, "serial")
		r.Word(x.Nickname, "radio name")
		r.Word(x.Callsign, "callsign")
	}

	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	or := func(v, empty string) string {
		return report.Or(r.Text(v), empty)
	}

	line("Installed copy:       %s", report.YesNo(d.Installed))
	line("Internet:             %s", s.Internet)
	line("SmartLink:            %s; error: %s", s.Link.State, or(s.Link.Error, "none"))
	line("Auto reconnect:       %s", report.YesNo(c.AutoReconnect))
	listen := "automatic"
	if c.ListenIP != "" {
		listen = r.Text(c.ListenIP)
	}
	line("Listen on:            %s", listen)
	line("Networks on this PC:  %s", or(strings.Join(s.LocalIPs, ", "), "none"))
	line("Allowed clients:      %s", or(strings.Join(c.Allow, ", "), "none"))
	line("Refused recently:     %s", or(strings.Join(s.Gateway.Blocked, ", "), "none"))
	line("Local gateway:        switched on: %s; running: %s at %s; error: %s", report.YesNo(c.Enabled), report.YesNo(s.Gateway.Running), or(s.Gateway.IP, "no address"), or(s.Gateway.Error, "none"))
	line("Windows Firewall:     %s; network type: %s", d.Firewall.State, report.Or(d.Firewall.Network, "not known"))
	line("\nRadios:")
	for _, x := range s.Link.Radios {
		mark := " "
		if x.Serial == c.RadioSerial {
			mark = "*"
		}
		// A version looks like an address, so it is not sent through the redactor.
		line("%s %s, firmware %s, %s, reachable from the internet: %s", mark, r.Text(x.Model), x.Version, r.Text(x.Status), report.YesNo(x.Reachable()))
	}
	if len(s.Link.Radios) == 0 {
		line("  none")
	}
	line("\nClient ports:")
	for _, p := range c.Ports {
		e := s.Gateway.PortErrors[p.Port]
		line("  %d %s; error: %s", p.Port, r.Text(p.Name), or(e, "none"))
	}
	line("\nConnected clients:")
	for _, x := range s.Gateway.Clients {
		line("  port %d from %s: %s for %s; round trip %.0f ms; commands %d bytes out, %d in; streams %d out, %d in, %d dropped",
			x.Port, r.Text(x.IP), x.State, now.Sub(time.Unix(x.Since, 0)).Round(time.Second), x.RTT, x.ToRadio, x.ToClient, x.UDPToRadio, x.UDPToCl, x.Dropped)
	}
	if len(s.Gateway.Clients) == 0 {
		line("  none")
	}
	return report.Report{App: "SliceLink", Hidden: "Email addresses, serial numbers, call signs, radio names and network addresses were",
		Details: b.String(), Redact: r.Text, Now: now}
}
