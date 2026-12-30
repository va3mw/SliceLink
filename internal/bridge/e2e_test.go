package bridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/logx"
	"github.com/va3mw/SliceLink/internal/smartlink"
)

const (
	serial   = "1234-5678-6600-0001"
	password = "hunter2-secret"
)

func cert(t *testing.T) tls.Certificate {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

func tlsListen(t *testing.T, c tls.Certificate) net.Listener {
	t.Helper()
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{c}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// fakeRadio speaks the radio's side of a SmartLink connection.
type fakeRadio struct {
	l        net.Listener
	udp      *net.UDPConn
	lines    chan string       // every command received
	regs     chan *net.UDPAddr // UDP registrations, one per client handle
	media    chan []byte       // stream packets received
	conns    chan net.Conn
	mu       sync.Mutex
	seen     map[string]bool
	next     int
	regCount int
}

func newRadio(t *testing.T, c tls.Certificate) *fakeRadio {
	t.Helper()
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	r := &fakeRadio{l: tlsListen(t, c), udp: u, lines: make(chan string, 1000), regs: make(chan *net.UDPAddr, 10),
		media: make(chan []byte, 10), conns: make(chan net.Conn, 10), seen: map[string]bool{}}
	go func() {
		for {
			c, err := r.l.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, err := u.ReadFromUDP(b)
			if err != nil {
				return
			}
			if s := string(b[:n]); strings.HasPrefix(s, "client udp_register handle=0x") {
				r.mu.Lock()
				r.regCount++
				if !r.seen[s] {
					r.seen[s] = true
					r.regs <- a
				}
				r.mu.Unlock()
			} else {
				r.media <- append([]byte{}, b[:n]...)
			}
		}
	}()
	return r
}

func (r *fakeRadio) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	first, err := br.ReadString('\n')
	if err != nil {
		return
	}
	seq, _, _ := strings.Cut(strings.TrimPrefix(first, "C"), "|")
	if !strings.HasSuffix(strings.TrimSpace(first), "|wan validate handle=ONE-TIME") {
		fmt.Fprintf(c, "R%s|50000001|\n", seq)
		return
	}
	r.mu.Lock()
	r.next++
	h := r.next
	r.mu.Unlock()
	fmt.Fprintf(c, "R%s|0|\nV3.8.21.0\nH%08X\n", seq, h)
	r.conns <- c
	for {
		s, err := br.ReadString('\n')
		if err != nil {
			if err != io.EOF { // cut off, not closed properly
				r.lines <- err.Error()
			}
			r.lines <- "EOF"
			return
		}
		r.lines <- strings.TrimSpace(s)
		if s == "\x04\n" {
			continue // the gateway must close its side itself
		}
		seq, cmd, _ := strings.Cut(strings.TrimSpace(s), "|")
		body := "ok"
		if strings.HasPrefix(cmd, "ping") {
			time.Sleep(30 * time.Millisecond)
		}
		if cmd == "client ip" {
			body = "203.0.113.9"
		}
		fmt.Fprintf(c, "R%s|0|%s\n", strings.TrimLeft(seq, "CD"), body)
	}
}

type rig struct {
	t       *testing.T
	radio   *fakeRadio
	bridge  *Bridge
	link    *smartlink.Client
	newLink func() *smartlink.Client
	cfg     *config.Store
	ports   Ports
	port    int // client port
	dir     string
	reject  bool // the login service refuses the refresh token
}

func freePort(t *testing.T, network string) int {
	t.Helper()
	if network == "tcp" {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return port(c)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	x := &rig{t: t, port: freePort(t, "tcp"), dir: t.TempDir(), radio: newRadio(t, cert(t))}

	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(q.Body).Decode(&b)
		if b["client_id"] != "test-app" || (b["password"] != password && (b["refresh_token"] == "" || x.reject)) {
			w.WriteHeader(403)
			io.WriteString(w, `{"error_description":"Wrong email or password."}`)
			return
		}
		io.WriteString(w, `{"id_token":"ID-TOKEN-SECRET","refresh_token":"REFRESH-SECRET"}`)
	}))
	t.Cleanup(auth.Close)

	sl := tlsListen(t, cert(t))
	go func() {
		for {
			c, err := sl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					switch s := sc.Text(); {
					case strings.HasPrefix(s, "application register ") && strings.HasSuffix(s, " token=ID-TOKEN-SECRET"):
						fmt.Fprintf(c, "application info public_ip=198.51.100.7\napplication user_settings callsign=VA3MW first_name=M last_name=W\n")
						fmt.Fprintf(c, "radio list serial=%s model=FLEX-6600 radio_name=Test\x7fRadio version=3.8.21.0 status=Available public_ip=127.0.0.1 public_tls_port=%d public_udp_port=%d\n",
							serial, x.radio.l.Addr().(*net.TCPAddr).Port, port(x.radio.udp))
					case s == "application connect serial="+serial+" hole_punch_port=0":
						fmt.Fprintf(c, "radio connect_ready handle=ONE-TIME serial=%s\n", serial)
					}
				}
			}()
		}
	}()

	l := logx.New(filepath.Join(x.dir, "logs"))
	l.SetTraffic(true)
	x.cfg = config.LoadFrom(filepath.Join(x.dir, "config.json"))
	_ = x.cfg.Update(func(c *config.Config) {
		c.ListenIP, c.RadioSerial, c.Allow = "127.0.0.1", serial, []string{"127.0.0.1"}
		c.Ports = []config.Port{{Name: "Morconi", Port: x.port}}
	})
	x.newLink = func() *smartlink.Client {
		return smartlink.New(smartlink.Options{
			AppID:  "test-app",
			Tokens: smartlink.TokenStore{Path: filepath.Join(x.dir, "token.dat")},
			Log:    l.Src("smartlink"), AuthURL: auth.URL, Server: sl.Addr().String(),
			TLS: &tls.Config{InsecureSkipVerify: true},
		})
	}
	x.link = x.newLink()
	x.ports = Ports{API: freePort(t, "udp"), Data: freePort(t, "udp"), Stream: freePort(t, "udp")}
	x.bridge = New(Options{Log: l, Config: x.cfg, Link: x.link, Ports: x.ports})
	t.Cleanup(func() { x.bridge.Stop(); x.link.Close(); l.Close() })
	return x
}

func (x *rig) up() *rig {
	x.t.Helper()
	if err := x.link.Login(context.Background(), "me@example.com", password); err != nil {
		x.t.Fatal(err)
	}
	x.until("radio list", func() bool { _, ok := x.link.Radio(serial); return ok })
	if err := x.bridge.Start(); err != nil {
		x.t.Fatal(err)
	}
	return x
}

func (x *rig) until(what string, f func() bool) {
	x.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f() {
			return
		}
	}
	x.t.Fatalf("timed out waiting for %s", what)
}

type localClient struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func (x *rig) dial() *localClient { x.t.Helper(); return x.dialPort(x.port) }

func (x *rig) dialPort(port int) *localClient {
	x.t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { c.Close() })
	return &localClient{x.t, c, bufio.NewReader(c)}
}

func (l *localClient) expect(want string) {
	l.t.Helper()
	_ = l.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := l.r.ReadString('\n')
	if err != nil || strings.TrimSpace(got) != want {
		l.t.Fatalf("client got %q (%v), want %q", got, err, want)
	}
}

func recv[T any](t *testing.T, what string, ch chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

func vitaPacket(tag byte) []byte {
	b := make([]byte, 64)
	b[0], b[9], b[10], b[11], b[63] = 0x38, 0x00, 0x1C, 0x2D, tag
	return b
}

func udpClient(t *testing.T) *net.UDPConn {
	t.Helper()
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return u
}

func TestLooksLikeALocalRadio(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	// The greeting must match a LAN radio's: no trace of the validate reply.
	c.expect("V3.8.21.0")
	c.expect("H00000001")

	u := udpClient(t)
	// udpport is answered by the gateway and never reaches the radio.
	fmt.Fprintf(c.c, "C1|client udpport %d\n", port(u))
	c.expect("R1|0|")
	fmt.Fprint(c.c, "CD2|slice list\r\n")
	c.expect("R2|0|ok")
	if got := recv(t, "command", x.radio.lines); got != "CD2|slice list" {
		t.Fatalf("radio got %q", got)
	}
	fmt.Fprint(c.c, "C3|client ip\n")
	c.expect("R3|0|127.0.0.1") // not the public address

	// Radio stream -> client's port, sent from the stream port.
	reg := recv(t, "UDP registration", x.radio.regs)
	x.radio.udp.WriteToUDP(vitaPacket(7), reg)
	b := make([]byte, 2048)
	_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, from, err := u.ReadFromUDP(b)
	if err != nil || n != 64 || b[63] != 7 || from.Port != x.ports.Stream {
		t.Fatalf("stream to client: n=%d from=%v err=%v", n, from, err)
	}
	// Client transmit audio -> radio.
	u.WriteToUDP(vitaPacket(9), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: x.ports.Data})
	if p := recv(t, "transmit stream", x.radio.media); p[63] != 9 {
		t.Fatalf("radio got the wrong stream packet")
	}
	st := x.bridge.Status()
	if len(st.Clients) != 1 || !st.Clients[0].Streams || st.Clients[0].State != stateConnected {
		t.Fatalf("status %+v", st)
	}
}

func TestLongAndSplitLines(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	c.expect("V3.8.21.0")
	c.expect("H00000001")
	long := "C5|" + strings.Repeat("x", 300_000)
	fmt.Fprint(c.c, long[:1000])
	time.Sleep(20 * time.Millisecond)
	fmt.Fprint(c.c, long[1000:]+"\nC6|a\nC7|b\n")
	for _, want := range []string{long, "C6|a", "C7|b"} {
		if got := recv(t, "command", x.radio.lines); got != want {
			t.Fatalf("radio got %d bytes, want %d", len(got), len(want))
		}
	}
	// An unfinished command must not be sent.
	fmt.Fprint(c.c, "C8|xmit 1")
	c.c.Close()
	recv(t, "goodbye", x.radio.lines)
	if got := recv(t, "close", x.radio.lines); got != "EOF" {
		t.Fatalf("radio got %q", got)
	}
}

func TestUnkeysWhenClientVanishes(t *testing.T) {
	x := newRig(t).up()
	for _, c := range []struct{ send, want []string }{
		{[]string{"C1|xmit 1"}, []string{"C1|xmit 1", "xmit 0", "\x04", "EOF"}},
		{[]string{"C1|transmit tune on"}, []string{"C1|transmit tune on", "transmit tune 0", "\x04", "EOF"}},
		// Another operator may be transmitting: do not unkey what we did not key.
		{[]string{"C1|xmit 1", "C2|xmit 0"}, []string{"C1|xmit 1", "C2|xmit 0", "\x04", "EOF"}},
	} {
		l := x.dial()
		if _, err := l.r.ReadString('H'); err != nil {
			t.Fatal(err)
		}
		for _, s := range c.send {
			fmt.Fprintln(l.c, s)
		}
		x.until("keying seen", func() bool { return len(x.radio.lines) == len(c.send) })
		l.c.Close()
		for _, want := range c.want {
			if got := recv(t, "command", x.radio.lines); got != want && !strings.HasSuffix(got, "|"+want) {
				t.Fatalf("radio got %q, want %q", got, want)
			}
		}
	}
}

func TestTwoClientsKeepTheirOwnStreams(t *testing.T) {
	x := newRig(t).up()
	var us [2]*net.UDPConn
	var regs [2]*net.UDPAddr
	for i := range us {
		c := x.dial()
		c.expect("V3.8.21.0")
		c.expect(fmt.Sprintf("H%08X", i+1))
		us[i] = udpClient(t)
		fmt.Fprintf(c.c, "C1|client udpport %d\n", port(us[i]))
		c.expect("R1|0|")
		regs[i] = recv(t, "UDP registration", x.radio.regs)
	}
	for i := range us {
		x.radio.udp.WriteToUDP(vitaPacket(byte(i+1)), regs[i])
	}
	b := make([]byte, 2048)
	for i, u := range us {
		_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, _, err := u.ReadFromUDP(b); err != nil || b[n-1] != byte(i+1) {
			t.Fatalf("client %d got packet %d (%v)", i+1, b[63], err)
		}
	}
}

func TestRefusesUnlistedClient(t *testing.T) {
	x := newRig(t)
	_ = x.cfg.Update(func(c *config.Config) { c.Allow = nil })
	x.up()
	c := x.dial()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.r.ReadByte(); err == nil {
		t.Fatal("an unlisted client got data")
	}
	if st := x.bridge.Status(); len(st.Clients) != 0 || len(st.Blocked) != 1 || len(x.radio.conns) != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestRefusesChangedCertificate(t *testing.T) {
	x := newRig(t)
	_ = x.cfg.Update(func(c *config.Config) { c.Pins[serial] = "0000" })
	x.up()
	c := x.dial()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.r.ReadByte(); err == nil {
		t.Fatal("connected despite a changed certificate")
	}
	x.until("error", func() bool { return strings.Contains(x.bridge.Status().Error, "certificate has changed") })
	if len(x.radio.conns) != 0 {
		t.Fatal("the handle was sent to an unverified radio")
	}
	if !x.bridge.Status().CertChanged {
		t.Fatal("the window is not told to offer the new certificate")
	}
	// Accepting it: the old one is forgotten and the gateway restarted.
	_ = x.cfg.Update(func(c *config.Config) { delete(c.Pins, serial) })
	if err := x.bridge.Start(); err != nil {
		t.Fatal(err)
	}
	if st := x.bridge.Status(); st.Error != "" || st.CertChanged {
		t.Fatalf("error not cleared: %+v", st)
	}
	c = x.dial()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.r.ReadByte(); err != nil {
		t.Fatalf("not connected after accepting: %v", err)
	}
}

func TestRadioDropClosesClientAndStopIsPrompt(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	c.expect("V3.8.21.0")
	c.expect("H00000001")
	recv(t, "connection", x.radio.conns).Close()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.r.ReadByte(); err == nil {
		t.Fatal("client was left connected")
	}
	d := x.dial()
	d.expect("V3.8.21.0")
	began := time.Now()
	x.bridge.Stop()
	if time.Since(began) > 2*time.Second {
		t.Fatal("Stop was slow")
	}
}

func TestSignInIsRememberedAndSecretsStayOutOfFiles(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	c.expect("V3.8.21.0")
	x.link.Close()
	x.link = x.newLink() // as after restarting the app
	if !x.link.Resume() {
		t.Fatal("no saved sign-in")
	}
	x.until("online", func() bool { return x.link.Status().State == smartlink.Online })
	err := filepath.Walk(x.dir, func(p string, i os.FileInfo, err error) error {
		if err != nil || i.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		for _, s := range []string{password, "ID-TOKEN-SECRET", "REFRESH-SECRET", "ONE-TIME", "me@example.com"} {
			if strings.Contains(string(b), s) {
				t.Errorf("%s contains %s", filepath.Base(p), s)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// A revoked sign-in must stop, not retry forever.
	x.link.Close()
	x.reject = true
	x.link.Resume()
	x.until("signed out", func() bool { return x.link.Status().State == smartlink.SignedOut })
	if x.link.Resume() {
		t.Fatal("a rejected sign-in was kept")
	}
}

func port(c *net.UDPConn) int { return c.LocalAddr().(*net.UDPAddr).Port }

func TestClientPortsAreIndependent(t *testing.T) {
	x := newRig(t).up()
	a := x.dial()
	a.expect("V3.8.21.0")
	a.expect("H00000001")

	// A port held by another program must not affect the rest.
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken, second := other.Addr().(*net.TCPAddr).Port, freePort(t, "tcp")
	set := func(ps ...config.Port) {
		_ = x.cfg.Update(func(c *config.Config) { c.Ports = ps })
		x.bridge.ApplyPorts()
	}
	first := config.Port{Name: "Renamed", Port: x.port}
	set(first, config.Port{Name: "Two", Port: second}, config.Port{Name: "Clash", Port: taken})
	b := x.dialPort(second)
	b.expect("V3.8.21.0")
	b.expect("H00000002")
	st := x.bridge.Status()
	if len(st.PortErrors) != 1 || st.PortErrors[taken] == "" || len(st.Clients) != 2 || st.Clients[0].Port != x.port || st.Clients[1].Port != second {
		t.Fatalf("status %+v", st)
	}

	// Removing one port drops only its own client.
	set(first)
	_ = b.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := b.r.ReadByte(); err == nil {
		t.Fatal("client of a removed port got data")
	}
	fmt.Fprint(a.c, "C1|info\n")
	a.expect("R1|0|ok")
	if _, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", second)); err == nil {
		t.Fatal("a removed port still accepts connections")
	}
	if PortFree("127.0.0.1", taken) || !PortFree("127.0.0.1", second) {
		t.Fatal("PortFree is wrong")
	}
}

func TestStreamPortClashDoesNotStopTheGateway(t *testing.T) {
	x := newRig(t)
	for _, p := range []int{x.ports.Data, x.ports.Stream} {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	x.up()
	x.dial().expect("V3.8.21.0")
}

// Every way a session can end must tell the radio, close TLS properly and stop
// the UDP registration.
func TestLeavesTheRadioCleanly(t *testing.T) {
	x := newRig(t).up()
	for name, end := range map[string]func(c *localClient){
		"client closes": func(c *localClient) { c.c.Close() },
		"client resets": func(c *localClient) { c.c.(*net.TCPConn).SetLinger(0); c.c.Close() },
		"dropped":       func(*localClient) { x.bridge.Kick(x.bridge.Status().Clients[0].ID) },
		"gateway off":   func(*localClient) { x.bridge.Stop(); _ = x.bridge.Start() },
	} {
		c := x.dial()
		if _, err := c.r.ReadString('H'); err != nil {
			t.Fatal(name, err)
		}
		recv(t, name+": UDP registration", x.radio.regs)
		fmt.Fprint(c.c, "C1|xmit 1\n")
		recv(t, name+": command", x.radio.lines)
		end(c)
		if got := recv(t, name+": unkey", x.radio.lines); !strings.HasSuffix(got, "|xmit 0") {
			t.Fatalf("%s: radio got %q, want xmit 0", name, got)
		}
		for _, want := range []string{"\x04", "EOF"} {
			if got := recv(t, name, x.radio.lines); got != want {
				t.Fatalf("%s: radio got %q, want %q", name, got, want)
			}
		}
		x.until(name+": session gone", func() bool { return len(x.bridge.Status().Clients) == 0 })
		x.radio.mu.Lock()
		n := x.radio.regCount
		x.radio.mu.Unlock()
		time.Sleep(150 * time.Millisecond) // three registration intervals
		x.radio.mu.Lock()
		if x.radio.regCount != n {
			t.Errorf("%s: still sending UDP registrations", name)
		}
		x.radio.mu.Unlock()
	}
}

// A client that connects while SmartLink is down is held and then served.
func TestAutoReconnect(t *testing.T) {
	x := newRig(t)
	if err := x.bridge.Start(); err != nil {
		t.Fatal(err)
	}
	c := x.dial()
	x.until("retry", func() bool { s := x.bridge.Status().Clients; return len(s) == 1 && s[0].State == "Retrying" })
	if err := x.link.Login(context.Background(), "me@example.com", password); err != nil {
		t.Fatal(err)
	}
	c.expect("V3.8.21.0")
	c.c.Close()

	// A client that gives up while waiting is let go at once.
	x.link.Logout()
	d := x.dial()
	x.until("retry", func() bool {
		for _, s := range x.bridge.Status().Clients {
			if s.State == "Retrying" {
				return true
			}
		}
		return false
	})
	d.c.Close()
	x.until("client gone", func() bool { return len(x.bridge.Status().Clients) == 0 })

	// With it off, the client is told straight away.
	_ = x.cfg.Update(func(c *config.Config) { c.AutoReconnect = false })
	began := time.Now()
	e := x.dial()
	_ = e.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := e.r.ReadByte(); err != io.EOF || time.Since(began) > time.Second {
		t.Fatalf("got %v after %s", err, time.Since(began))
	}
}

func TestRecover(t *testing.T) {
	x := newRig(t)
	hold, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", x.port))
	if err != nil {
		t.Fatal(err)
	}
	_ = x.bridge.Start()
	if len(x.bridge.Status().PortErrors) != 1 {
		t.Fatal("port clash not reported")
	}
	hold.Close()
	x.bridge.Recover()
	if st := x.bridge.Status(); len(st.PortErrors) != 0 {
		t.Fatalf("%+v", st)
	}
	x.bridge.Stop()
	x.bridge.Recover()
	if !x.bridge.Status().Running {
		t.Fatal("not started again")
	}
}

func cwPacket(text string) []byte {
	b := make([]byte, 28, 28+len(text)+4)
	b[0], b[1] = 0x38, 0xD0 // as FlexLib: stream and class IDs, both timestamps
	b[9], b[10], b[11] = 0x00, 0x1C, 0x2D
	b[12], b[13], b[14], b[15] = 0x53, 0x4C, 0x03, 0xE3
	b = append(b, text...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// A CW key left down must be released, whichever way the client keyed.
func TestUnkeysCW(t *testing.T) {
	x := newRig(t).up()
	const h = " client_handle=0x4a2b11c0"
	down := func(i int) string { return fmt.Sprintf("cw key 1 time=0xfffe index=%d", i) + h }
	up := func(i int) string { return fmt.Sprintf("cw key 0 time=0x0010 index=%d", i) + h }
	for name, c := range map[string]struct {
		tcp, udp []string
		want     []string // start of each command after the client leaves
	}{
		"immediate":            {tcp: []string{"cw key immediate 1"}, want: []string{"cw key immediate 0"}},
		"released":             {tcp: []string{"cw key immediate 1", "cw key immediate 0"}},
		"timed":                {tcp: []string{down(7)}, want: []string{"cw key 0 time=0x", "cw key immediate 0"}},
		"only over UDP":        {udp: []string{down(7), down(7)}, want: []string{"cw key 0 time=0x", "cw key immediate 0"}},
		"late copy of a press": {udp: []string{down(7), up(8)}, tcp: []string{down(7), up(8)}},
		"PTT":                  {tcp: []string{"cw ptt 1 time=0x1 index=1" + h}, want: []string{"cw ptt 0 time=0x", "xmit 0"}},
	} {
		l := x.dial()
		if _, err := l.r.ReadString('H'); err != nil {
			t.Fatal(name, err)
		}
		u := udpClient(t)
		for _, s := range c.udp {
			u.WriteToUDP(cwPacket(s), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: x.ports.Data})
			if got := recv(t, name, x.radio.media); !bytes.Contains(got, []byte(s)) {
				t.Fatalf("%s: CW packet changed on the way", name)
			}
		}
		for i, s := range c.tcp {
			fmt.Fprintf(l.c, "C%d|%s\n", i+1, s)
			recv(t, name, x.radio.lines)
		}
		l.c.Close()
		for _, want := range append(c.want, "\x04") {
			got := recv(t, name, x.radio.lines)
			if _, cmd, ok := strings.Cut(got, "|"); ok {
				got = cmd
			}
			if !strings.HasPrefix(got, want) {
				t.Fatalf("%s: radio got %q, want %q", name, got, want)
			}
			if strings.Contains(want, "key 0 time") && !strings.HasSuffix(got, " index=8"+h) {
				t.Fatalf("%s: %q does not follow the client's last event", name, got)
			}
		}
		recv(t, name, x.radio.lines) // EOF
	}
}

func TestPortAvailability(t *testing.T) {
	x := newRig(t)
	_ = x.cfg.Update(func(c *config.Config) { c.ListenIP = "127.0.0.1" })
	if !PortFree("127.0.0.1", x.port) || x.bridge.Listening(x.port) {
		t.Fatal("a free port was reported as taken")
	}
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		l, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", host, x.port))
		if err != nil {
			t.Fatal(err)
		}
		if PortFree("127.0.0.1", x.port) {
			t.Errorf("another program on %s was not noticed", host)
		}
		l.Close()
	}
	x.up()
	if !x.bridge.Listening(x.port) {
		t.Error("the gateway does not recognize its own port")
	}
}

func TestStatusHasRoundTrip(t *testing.T) {
	x := newRig(t).up()
	c := x.dial()
	c.expect("V3.8.21.0")
	c.expect("H00000001")
	if got := x.bridge.Status().Clients[0].RTT; got != 0 {
		t.Fatalf("round trip %v before any command", got)
	}
	fmt.Fprint(c.c, "C1|ping ms_timestamp=1\n")
	c.expect("R1|0|ok")
	if got := x.bridge.Status().Clients[0].RTT; got < 29 || got > 500 {
		t.Fatalf("round trip %v ms, want about 30", got)
	}
	if got := recv(t, "command", x.radio.lines); got != "C1|ping ms_timestamp=1" || len(x.radio.lines) != 0 {
		t.Fatalf("extra commands were sent to the radio (first: %q)", got)
	}
}
