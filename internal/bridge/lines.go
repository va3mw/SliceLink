package bridge

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// validateSeq is the sequence number of the gateway's own "wan validate"
// command. It is far above what a client counts to, so its reply can be told
// apart from the client's.
const validateSeq = 900000001

// command is a client line, "C12|slice list" (or "CD12|..." with debug on).
type command struct {
	seq  uint64
	text string
}

func parseCommand(line []byte) (command, bool) {
	head, text, ok := strings.Cut(strings.Trim(string(line), "\r\n"), "|")
	if !ok || len(head) < 2 || (head[0] != 'C' && head[0] != 'c') {
		return command{}, false
	}
	head = strings.TrimLeft(head[1:], "Dd")
	seq, err := strconv.ParseUint(head, 10, 64)
	if err != nil {
		return command{}, false
	}
	return command{seq, strings.TrimSpace(text)}, true
}

// udpPort reads "client udpport 4991".
func (c command) udpPort() (int, bool) {
	f := strings.Fields(strings.ToLower(c.text))
	if len(f) != 3 || f[0] != "client" || f[1] != "udpport" {
		return 0, false
	}
	p, err := strconv.Atoi(f[2])
	return p, err == nil && p > 0 && p <= 65535
}

func (c command) isClientIP() bool {
	f := strings.Fields(strings.ToLower(c.text))
	return len(f) == 2 && f[0] == "client" && f[1] == "ip"
}

// keying is a command that starts (on) or ends a transmission.
type keying struct {
	what  string // "xmit", "tune", "cw key" or "cw ptt"
	on    bool
	index int64 // CW only: the client's count of key events, 0 = none
	time  string
	owner string // CW only: "client_handle=0x..."
	since time.Time
}

// keyKinds is the order in which transmissions are ended.
var keyKinds = []string{"cw key", "cw ptt", "tune", "xmit"}

func (c command) keying() (keying, bool) {
	f := strings.Fields(strings.ToLower(c.text))
	isOn := func(s string) bool { return s == "1" || s == "on" }
	k := keying{since: time.Now()}
	switch {
	case len(f) >= 2 && f[0] == "xmit":
		k.what, k.on = "xmit", isOn(f[1])
	case len(f) >= 3 && f[0] == "transmit" && f[1] == "tune":
		k.what, k.on = "tune", isOn(f[2])
	case len(f) >= 3 && f[0] == "cw" && (f[1] == "key" || f[1] == "ptt"):
		// "cw key immediate 1", or "cw key 1 time=0x1a2b index=7 client_handle=0x..."
		k.what = "cw " + f[1]
		f = f[2:]
		if f[0] == "immediate" && len(f) > 1 {
			f = f[1:]
		}
		k.on = isOn(f[0])
		for _, a := range f[1:] {
			switch name, v, _ := strings.Cut(a, "="); name {
			case "index":
				k.index, _ = strconv.ParseInt(v, 10, 64)
			case "time":
				k.time = v
			case "client_handle":
				k.owner = a
			}
		}
	default:
		return k, false
	}
	return k, true
}

// undo lists the commands that end this transmission. index is the last CW
// event number the client used.
func (k keying) undo(index int64) []string {
	switch k.what {
	case "xmit":
		return []string{"xmit 0"}
	case "tune":
		return []string{"transmit tune 0"}
	}
	var out []string
	if k.index > 0 {
		// The radio orders these by number and time, so continue the client's.
		cmd := k.what + " 0"
		if d := strings.TrimPrefix(k.time, "0x"); d != "" {
			if t, err := strconv.ParseUint(d, 16, 64); err == nil {
				t += uint64(time.Since(k.since).Milliseconds())
				d2 := fmt.Sprintf("%0*x", len(d), t)
				cmd += " time=0x" + d2[len(d2)-len(d):] // wraps like the client's clock
			}
		}
		cmd += fmt.Sprintf(" index=%d", index+1)
		if k.owner != "" {
			cmd += " " + k.owner
		}
		out = append(out, cmd)
	}
	if k.what == "cw key" {
		return append(out, "cw key immediate 0")
	}
	return append(out, "xmit 0")
}

// cwStream returns the command inside a CW stream packet. Clients send each key
// event this way too, several times, as it arrives sooner than over TCP.
func cwStream(b []byte) (command, bool) {
	const packetClass = 0x03E3
	if !isVita(b) {
		return command{}, false
	}
	off := 4
	if t := b[0] >> 4; t == 1 || t == 3 { // stream ID
		off += 4
	}
	if int(b[off+6])<<8|int(b[off+7]) != packetClass {
		return command{}, false
	}
	off += 8
	if b[1]>>6 != 0 { // whole-second timestamp
		off += 4
	}
	if b[1]>>4&3 != 0 { // fractional timestamp
		off += 8
	}
	if len(b) < off {
		return command{}, false
	}
	return command{text: strings.Trim(string(b[off:]), "\x00\r\n ")}, true
}

// reply reads "R12|0|body".
func parseReply(line []byte) (seq uint64, code string, ok bool) {
	if len(line) < 2 || line[0] != 'R' {
		return 0, "", false
	}
	p := bytes.SplitN(bytes.Trim(line[1:], "\r\n"), []byte("|"), 3)
	if len(p) < 2 {
		return 0, "", false
	}
	seq, err := strconv.ParseUint(string(p[0]), 10, 64)
	return seq, string(p[1]), err == nil
}

// parseHandle reads "H1A2B3C4D".
func parseHandle(line []byte) (string, bool) {
	s := strings.TrimSpace(string(line))
	if len(s) < 2 || s[0] != 'H' {
		return "", false
	}
	h := strings.ToUpper(strings.TrimPrefix(strings.TrimPrefix(s[1:], "0x"), "0X"))
	if _, err := strconv.ParseUint(h, 16, 32); err != nil {
		return "", false
	}
	return h, true
}

// isVita reports whether b looks like a FlexRadio VITA-49 packet.
func isVita(b []byte) bool {
	if len(b) < 16 || b[0]&0x08 == 0 {
		return false
	}
	off := 4
	if t := b[0] >> 4; t == 1 || t == 3 { // has a stream ID
		off = 8
	}
	return b[off+1] == 0x00 && b[off+2] == 0x1C && b[off+3] == 0x2D
}
