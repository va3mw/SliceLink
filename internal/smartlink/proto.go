package smartlink

import (
	"strconv"
	"strings"
)

// Radio is one entry in the account's SmartLink radio list.
type Radio struct {
	Serial   string `json:"serial"`
	Model    string `json:"model"`
	Nickname string `json:"nickname"`
	Callsign string `json:"callsign"`
	Version  string `json:"version"`
	Status   string `json:"status"`
	PublicIP string `json:"public_ip"`
	TLSPort  int    `json:"tls_port"` // 0 = no forwarded or UPnP port
	UDPPort  int    `json:"udp_port"`
}

// Reachable reports whether the radio site has a usable port mapping.
func (r Radio) Reachable() bool { return r.PublicIP != "" && r.TLSPort > 0 && r.UDPPort > 0 }

func parseKV(s string) map[string]string {
	m := map[string]string{}
	for _, f := range strings.Fields(s) {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[k] = v
		}
	}
	return m
}

func portPair(kv map[string]string, tls, udp string) (int, int) {
	t, _ := strconv.Atoi(kv[tls])
	u, _ := strconv.Atoi(kv[udp])
	if t < 1 || t > 65535 || u < 1 || u > 65535 {
		return 0, 0
	}
	return t, u
}

// parseRadioList reads the body of "radio list a=b c=d|a=b c=d".
func parseRadioList(body string) []Radio {
	out := []Radio{}
	for _, part := range strings.Split(body, "|") {
		kv := parseKV(part)
		if kv["serial"] == "" {
			continue
		}
		r := Radio{
			Serial: kv["serial"], Model: kv["model"], Callsign: kv["callsign"],
			Nickname: strings.ReplaceAll(kv["radio_name"], "\x7f", " "),
			Version:  kv["version"], Status: kv["status"], PublicIP: kv["public_ip"],
		}
		// Ports forwarded by hand win over UPnP.
		r.TLSPort, r.UDPPort = portPair(kv, "public_tls_port", "public_udp_port")
		if r.TLSPort == 0 && kv["upnp_supported"] == "1" {
			r.TLSPort, r.UDPPort = portPair(kv, "public_upnp_tls_port", "public_upnp_udp_port")
		}
		out = append(out, r)
	}
	return out
}
