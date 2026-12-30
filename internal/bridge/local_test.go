package bridge

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/va3mw/SliceLink/internal/config"
)

// lanRig listens on this PC's network address, as the real program does.
func lanRig(t *testing.T) (*rig, string) {
	t.Helper()
	ip, err := ListenIP("")
	if err != nil {
		t.Skip(err)
	}
	x := newRig(t)
	_ = x.cfg.Update(func(c *config.Config) { c.ListenIP, c.Allow = "", []string{"127.0.0.1", ip.String()} })
	return x, ip.String()
}

func TestThisPCAndNetworkAtOnce(t *testing.T) {
	x, lan := lanRig(t)
	x.up()
	for i, host := range []string{"127.0.0.1", lan} {
		conn, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(x.port)))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		c := &localClient{t, conn, bufio.NewReader(conn)}
		c.expect("V3.8.21.0")
		c.expect(fmt.Sprintf("H%08X", i+1))
		u, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(host), 0)))
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		fmt.Fprintf(conn, "C1|client udpport %d\n", port(u))
		c.expect("R1|0|")
		fmt.Fprint(conn, "C2|client ip\n")
		c.expect("R2|0|" + host)

		x.radio.udp.WriteToUDP(vitaPacket(7), recv(t, "UDP registration", x.radio.regs))
		b := make([]byte, 2048)
		_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, from, err := u.ReadFromUDP(b)
		if err != nil || n != 64 || from.IP.String() != host || from.Port != x.ports.Stream {
			t.Fatalf("%s: stream n=%d from=%v err=%v", host, n, from, err)
		}
		u.WriteToUDP(vitaPacket(9), &net.UDPAddr{IP: net.ParseIP(host), Port: x.ports.Data})
		if p := recv(t, "transmit stream", x.radio.media); p[63] != 9 {
			t.Fatal("radio got the wrong stream packet")
		}
	}
	if n := len(x.bridge.Status().Clients); n != 2 {
		t.Fatalf("%d clients", n)
	}
	x.bridge.Stop()
	if !PortFree("", x.port) {
		t.Fatal("a port was left open")
	}
}

func TestThisPCStillNeedsAllow(t *testing.T) {
	x, lan := lanRig(t)
	_ = x.cfg.Update(func(c *config.Config) { c.Allow = []string{lan} })
	x.up()
	c := x.dial()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.r.ReadByte(); err == nil {
		t.Fatal("got data without being allowed")
	}
	if b := x.bridge.Status().Blocked; len(b) != 1 || b[0] != "127.0.0.1" {
		t.Fatalf("blocked %v", b)
	}
}

func TestLocalPortClashKeepsTheNetworkPort(t *testing.T) {
	x, lan := lanRig(t)
	hold, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", x.port))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	if PortFree("", x.port) {
		t.Error("the clash was not noticed")
	}
	x.up()
	conn, err := net.Dial("tcp", net.JoinHostPort(lan, strconv.Itoa(x.port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	(&localClient{t, conn, bufio.NewReader(conn)}).expect("V3.8.21.0")
}

func TestWebPagesCannotSendCommands(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	fmt.Fprint(c.c, "POST / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\nC1|xmit 1\n")
	_ = c.c.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _ = io.Copy(io.Discard, c.r)
	x.until("the session to end", func() bool { return len(x.bridge.Status().Clients) == 0 })
	for {
		select {
		case l := <-x.radio.lines:
			if l != "\x04" && l != "EOF" { // the goodbye
				t.Fatalf("the radio got %q", l)
			}
		default:
			return
		}
	}
}
