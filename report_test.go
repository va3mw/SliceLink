package main

import (
	"strings"
	"testing"
	"time"

	"github.com/va3mw/SliceLink/internal/bridge"
	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/firewall"
	"github.com/va3mw/SliceLink/internal/report"
	"github.com/va3mw/SliceLink/internal/smartlink"
)

const testSerial = "1234-5678-6600-9012"

func testReport() report.Report {
	c := *config.Default()
	c.Email, c.RadioSerial, c.Enabled = "some.operator@example.org", testSerial, true
	c.Allow = []string{"192.168.7.50"}
	c.Ports = []config.Port{{Name: "Morconi", Port: 4992}}
	now := time.Now().Truncate(time.Second) // clients carry whole seconds
	d := reportData{
		Firewall: firewall.Status{State: firewall.Blocked, Network: "private"},
		Status: Status{
			Config: c, Version: "9.9.9", Internet: "up", LocalIPs: []string{"192.168.7.20"},
			Link: smartlink.Status{State: "online", Callsign: "N0CALL", Error: "dial tcp 198.51.100.9:443: refused", Radios: []smartlink.Radio{
				{Serial: testSerial, Model: "FLEX-6600M", Nickname: "Cottage Rig", Callsign: "N0CALL", Version: "4.1.5.39", Status: "Available", PublicIP: "203.0.113.5", TLSPort: 4994, UDPPort: 4993}}},
			Gateway: bridge.Status{Running: true, IP: "192.168.7.20", Blocked: []string{"192.168.7.66"},
				Clients: []bridge.Client{{Port: 4992, IP: "192.168.7.50", State: "Connected", RTT: 41, Since: now.Add(-time.Minute).Unix()}}},
		},
		OwnPublicIP: "198.51.100.77", User: "someuser", Computer: "SHACKPC",
	}
	r := d.report(now)
	r.Version, r.Again = report.Version{Version: "9.9.9", Latest: "9.9.9"}, true
	r.Crash = "panic: test\n" + `C:/Users/someuser/x.go:1`
	r.Logs = []string{"10:00:00.000 INFO    app        settings in C:\\Users\\someuser\\AppData\\Roaming\\SliceLink",
		"10:00:01.000 INFO    gateway    gateway on at 192.168.7.20 for radio " + testSerial,
		"10:00:02.000 WARN    Morconi    n0call cottage rig SHACKPC 203.0.113.5 198.51.100.77 ``` some.operator"}
	return r
}

func TestReportHidesPrivateDetails(t *testing.T) {
	got := testReport().Text()
	low := strings.ToLower(got)
	for _, private := range []string{"some.operator", "example.org", testSerial, "n0call", "cottage rig", "192.168.", "203.0.113", "198.51.100", "someuser", "shackpc"} {
		if strings.Contains(low, private) {
			t.Errorf("the report shows %q", private)
		}
	}
	for _, useful := range []string{"FLEX-6600M", "firmware 4.1.5.39", "9.9.9 (latest version)", "yes, the user confirmed", "4992 Morconi",
		"[network 1, this PC]", "Windows Firewall:     blocked; network type: private", "Allowed clients:      [network 1, device 1]", "from [network 1, device 1]: Connected for 1m0s; round trip 41 ms", "panic: test"} {
		if !strings.Contains(got, useful) {
			t.Errorf("the report lacks %q", useful)
		}
	}
	if n := strings.Count(got, "```"); n%2 != 0 {
		t.Errorf("%d code fences", n)
	}
	if t.Failed() {
		t.Log(got)
	}
}
