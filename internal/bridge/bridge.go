// Package bridge makes a SmartLink radio look like a local one: it listens on
// the LAN for raw FlexRadio API clients, on one TCP port per configured client,
// and gives each connection its own SmartLink connection to the radio.
package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/logx"
	"github.com/va3mw/SliceLink/internal/smartlink"
)

const maxSessions = 8

// Ports are the UDP ports shared by every client. A radio takes client streams
// on Data, UDP registration on API and sends its own streams from Stream.
type Ports struct{ API, Data, Stream int }

// Link is the part of the SmartLink client the bridge needs.
type Link interface {
	Radio(serial string) (smartlink.Radio, bool)
	ConnectHandle(ctx context.Context, serial string) (string, error)
	PublicIP() string
}

type Options struct {
	Log      *logx.Logger
	Config   *config.Store
	Link     Link
	OnChange func()
	Ports    Ports // zero = 4992, 4991 and 4993
}

type Bridge struct {
	o   Options
	log *logx.Source

	mu       sync.Mutex
	ctx      context.Context // nil when stopped
	cancel   context.CancelFunc
	wg       *sync.WaitGroup
	serial   string
	ip       netip.Addr
	err      string
	ports    map[int]*listener
	portErr  map[int]string
	sessions []*session
	nextID   int
	blocked  map[netip.Addr]time.Time
	udpOut   *net.UDPConn
	udpLocal *net.UDPConn // sends streams to programs on this PC; may be nil
}

// listener is one open client port.
type listener struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(o Options) *Bridge {
	return &Bridge{o: o, log: o.Log.Src("gateway"), blocked: map[netip.Addr]time.Time{}}
}

func (b *Bridge) changed() {
	if b.o.OnChange != nil {
		b.o.OnChange()
	}
}

// Client is one row in the window's client list.
type Client struct {
	ID         int     `json:"id"`
	Port       int     `json:"port"` // the client port it came in on
	IP         string  `json:"ip"`
	State      string  `json:"state"`
	Handle     string  `json:"handle"`
	Since      int64   `json:"since"` // Unix seconds
	UDPPort    int     `json:"udp_port"`
	Streams    bool    `json:"streams"`
	Keyed      bool    `json:"keyed"`
	ToRadio    uint64  `json:"to_radio"`
	ToClient   uint64  `json:"to_client"`
	UDPToRadio uint64  `json:"udp_to_radio"`
	UDPToCl    uint64  `json:"udp_to_client"`
	Dropped    uint64  `json:"dropped"`
	RTT        float64 `json:"rtt_ms"` // average over 1 s, 0 = unknown
}

type Status struct {
	Running bool   `json:"running"`
	IP      string `json:"ip"`
	Error   string `json:"error"`
	// CertChanged is set when Error is about the radio's certificate.
	CertChanged bool     `json:"cert_changed"`
	Clients     []Client `json:"clients"`
	Blocked     []string `json:"blocked"` // refused in the last few minutes

	PortErrors map[int]string `json:"port_errors"` // client ports that could not be opened
}

func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := Status{Running: b.ctx != nil, Error: b.err, CertChanged: b.err == errCertChanged.Error(), Clients: []Client{}, Blocked: []string{}, PortErrors: maps.Clone(b.portErr)}
	if b.ctx != nil {
		st.IP = b.ip.String()
	}
	for _, s := range b.sessions {
		s.mu.Lock()
		c := Client{ID: s.id, Port: s.port, IP: s.ip.String(), State: s.state, Handle: s.handle, Since: s.start.Unix(), Keyed: len(s.keyed) > 0}
		s.mu.Unlock()
		c.UDPPort, c.Streams = int(s.udpPort.Load()), s.udpUp.Load()
		c.ToRadio, c.ToClient = s.toRadio.Load(), s.toClient.Load()
		c.UDPToRadio, c.UDPToCl, c.Dropped = s.udpToRadio.Load(), s.udpToCl.Load(), s.udpDropped.Load()
		c.RTT = float64(s.rtt.average(time.Now()).Microseconds()) / 1000
		st.Clients = append(st.Clients, c)
	}
	for ip, t := range b.blocked {
		if time.Since(t) > 5*time.Minute {
			delete(b.blocked, ip)
			continue
		}
		st.Blocked = append(st.Blocked, ip.String())
	}
	slices.Sort(st.Blocked)
	return st
}

// Start opens the local ports for the selected radio.
func (b *Bridge) Start() error {
	b.Stop()
	err := b.start()
	b.mu.Lock()
	was := b.err
	b.err = ""
	if err != nil {
		b.err = err.Error()
	}
	repeat := b.err == was // auto reconnect is trying again
	b.mu.Unlock()
	if err != nil && !repeat {
		b.log.Error("gateway not started: %v", err)
	}
	b.changed()
	return err
}

func (b *Bridge) start() error {
	cfg := b.o.Config.Get()
	if cfg.RadioSerial == "" {
		return errors.New("choose a radio first")
	}
	ip, err := ListenIP(cfg.ListenIP)
	if err != nil {
		return err
	}
	p := b.o.Ports
	if p == (Ports{}) {
		p = Ports{API: config.DefaultPort, Data: 4991, Stream: 4993}
	}

	ctx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	// These ports only carry streams, so a clash with SmartSDR or DAX on this PC
	// must not stop the gateway.
	out, err := listenUDP(ctx, ip, p.Stream)
	if err != nil {
		b.log.Debug("UDP port %d is in use, sending streams from another port: %v", p.Stream, err)
		if out, err = listenUDP(ctx, ip, 0); err != nil {
			cancel()
			return fmt.Errorf("cannot use address %s: %w", ip, err)
		}
	}
	run(func() { b.fromClients(ctx, out) })
	var local *net.UDPConn
	if !ip.IsLoopback() {
		if local, err = listenUDP(ctx, loopback, p.Stream); err != nil {
			local, err = listenUDP(ctx, loopback, 0)
		}
		if err != nil {
			b.log.Warn("cannot send streams to programs on this PC at %s: %v", loopback, err)
			local = nil
		} else {
			run(func() { b.fromClients(ctx, local) })
		}
	}
	for _, port := range []int{p.Data, p.API} {
		for _, a := range listenOn(ip) {
			c, err := listenUDP(ctx, a, port)
			if err != nil {
				b.log.Warn("UDP port %d on %s is in use by another program (SmartSDR or DAX?); transmit audio from clients may not work: %v", port, a, err)
				continue
			}
			run(func() { b.fromClients(ctx, c) })
		}
	}

	b.mu.Lock()
	b.ctx, b.cancel, b.wg, b.serial, b.ip, b.udpOut, b.udpLocal = ctx, cancel, wg, cfg.RadioSerial, ip, out, local
	b.ports, b.portErr = map[int]*listener{}, map[int]string{}
	b.mu.Unlock()
	b.log.Info("gateway on at %s for radio %s", ip, cfg.RadioSerial)
	b.ApplyPorts()
	return nil
}

// loopback is where programs on this PC can connect, besides the LAN address.
var loopback = netip.AddrFrom4([4]byte{127, 0, 0, 1})

func listenOn(ip netip.Addr) []netip.Addr {
	if ip.IsLoopback() {
		return []netip.Addr{ip}
	}
	return []netip.Addr{ip, loopback}
}

func listenUDP(ctx context.Context, ip netip.Addr, port int) (*net.UDPConn, error) {
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(port))))
	if err != nil {
		return nil, err
	}
	_ = c.SetReadBuffer(1 << 20)
	_ = c.SetWriteBuffer(1 << 20)
	context.AfterFunc(ctx, func() { c.Close() })
	return c, nil
}

// ApplyPorts opens and closes client ports to match the settings. Clients on
// ports that did not change stay connected. Not safe to call at the same time
// as Start or Stop.
func (b *Bridge) ApplyPorts() {
	want := map[int]string{}
	for _, p := range b.o.Config.Get().Ports {
		want[p.Port] = p.Name
	}
	b.mu.Lock()
	ctx, ip, before := b.ctx, b.ip, b.portErr
	var gone []*listener
	for port, l := range b.ports {
		if _, ok := want[port]; !ok {
			gone = append(gone, l)
			delete(b.ports, port)
		}
	}
	open := maps.Clone(b.ports)
	b.mu.Unlock()
	if ctx == nil {
		return
	}
	for _, l := range gone {
		l.cancel()
		l.wg.Wait()
	}
	errs := map[int]string{}
	for port, name := range want {
		if open[port] != nil {
			continue
		}
		l, err := b.openPort(ctx, ip, port)
		if err != nil {
			errs[port] = err.Error()
			if before[port] != errs[port] {
				b.log.Error("%s: cannot open port %d: %v", name, port, err)
			}
			continue
		}
		b.log.Info("%s: listening on %s:%d", name, ip, port)
		b.mu.Lock()
		b.ports[port] = l
		b.mu.Unlock()
	}
	b.mu.Lock()
	b.portErr = errs
	b.mu.Unlock()
	b.changed()
}

func (b *Bridge) openPort(ctx context.Context, ip netip.Addr, port int) (*listener, error) {
	tcp, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(port))))
	if err != nil {
		return nil, err
	}
	l := &listener{}
	ctx, l.cancel = context.WithCancel(ctx)
	context.AfterFunc(ctx, func() { tcp.Close() })
	l.wg.Add(1)
	go func() { defer l.wg.Done(); b.accept(ctx, &l.wg, tcp, port) }()
	if !ip.IsLoopback() {
		// Another program holding the port here must not stop LAN clients.
		if c, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(loopback, uint16(port)))); err != nil {
			b.log.Warn("programs on this PC cannot use %s:%d, only %s: %v", loopback, port, ip, err)
		} else {
			context.AfterFunc(ctx, func() { c.Close() })
			l.wg.Add(1)
			go func() { defer l.wg.Done(); b.accept(ctx, &l.wg, c, port) }()
		}
	}
	// A client may send its UDP registration to the port it connects to. This
	// fails harmlessly for 4992, which start has already opened.
	for _, a := range listenOn(ip) {
		if c, err := listenUDP(ctx, a, port); err == nil {
			l.wg.Add(1)
			go func() { defer l.wg.Done(); b.fromClients(ctx, c) }()
		}
	}
	return l, nil
}

// Recover repairs what auto reconnect can: a gateway that did not start, ports
// that were in use, and a LAN address that changed. Like ApplyPorts, it must
// not run at the same time as Start or Stop.
func (b *Bridge) Recover() {
	st := b.Status()
	if !st.Running {
		_ = b.Start()
		return
	}
	if want := b.o.Config.Get().ListenIP; want == "" && !slices.Contains(LocalIPs(), st.IP) {
		if ip, err := ListenIP(want); err == nil {
			b.log.Warn("this PC's address changed from %s to %s; restarting the gateway", st.IP, ip)
			_ = b.Start()
			return
		}
	}
	if len(st.PortErrors) > 0 {
		b.ApplyPorts()
	}
}

// Stop closes every client and the local ports.
func (b *Bridge) Stop() {
	b.mu.Lock()
	cancel, wg, ports := b.cancel, b.wg, b.ports
	b.ctx, b.cancel, b.ports, b.portErr = nil, nil, nil, nil
	b.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	for _, l := range ports {
		l.wg.Wait()
	}
	wg.Wait()
	b.log.Info("gateway off")
	b.changed()
}

var errKicked = errors.New("dropped from the window")

// Kick disconnects one client.
func (b *Bridge) Kick(id int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		if s.id == id {
			s.mu.Lock()
			if s.cancel != nil {
				s.cancel(errKicked)
			}
			s.mu.Unlock()
		}
	}
}

func (b *Bridge) allowed(ip netip.Addr) bool {
	for _, a := range b.o.Config.Get().Allow {
		if p, err := config.ParseAllow(a); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

func (b *Bridge) accept(ctx context.Context, wg *sync.WaitGroup, l *net.TCPListener, port int) {
	for {
		c, err := l.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		ip := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !b.allowed(ip) {
			b.mu.Lock()
			last, known := b.blocked[ip]
			b.blocked[ip] = time.Now()
			b.mu.Unlock()
			if !known || time.Since(last) > time.Minute {
				b.log.Warn("refused %s on port %d: it is not an allowed client", ip, port)
			}
			c.Close()
			b.changed()
			continue
		}
		b.mu.Lock()
		if len(b.sessions) >= maxSessions {
			b.mu.Unlock()
			b.log.Warn("refused %s: already serving %d clients", ip, maxSessions)
			c.Close()
			continue
		}
		b.nextID++
		s := &session{b: b, id: b.nextID, port: port, log: b.o.Log.Src(fmt.Sprintf("client %d", b.nextID)), local: c, ip: ip,
			start: time.Now(), state: "Accepted", keyed: map[string]keying{}, ipSeq: map[uint64]bool{}}
		b.sessions = append(b.sessions, s)
		b.err = "" // about an earlier client
		serial := b.serial
		b.mu.Unlock()
		s.log.Info("connection from %s on port %d", c.RemoteAddr(), port)
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.run(ctx, serial)
			switch {
			case ctx.Err() != nil:
				s.log.Info("disconnected (port closed) %s", s.summary())
				err = nil
			case errors.Is(err, errClientClosed), errors.Is(err, errKicked):
				s.log.Info("disconnected (%v) %s", err, s.summary())
				err = nil
			default:
				s.log.Warn("disconnected (%v) %s", err, s.summary())
			}
			b.mu.Lock()
			b.sessions = slices.DeleteFunc(b.sessions, func(x *session) bool { return x == s })
			b.err = ""
			if err != nil {
				b.err = err.Error()
			}
			b.mu.Unlock()
			b.changed()
		}()
		b.changed()
	}
}

// checkPin accepts the radio's certificate if it is the one seen first.
func (b *Bridge) checkPin(serial, fp string) error {
	switch b.o.Config.Get().Pins[serial] {
	case fp:
		return nil
	case "":
		b.log.Info("remembering the certificate of radio %s", serial)
		return b.o.Config.Update(func(c *config.Config) { c.Pins[serial] = fp })
	}
	return errCertChanged
}

func (b *Bridge) sendStream(p []byte, to netip.AddrPort) error {
	c := b.udpOut
	if to.Addr().IsLoopback() && b.udpLocal != nil {
		c = b.udpLocal // a socket on the LAN address cannot reach it
	}
	_, err := c.WriteToUDPAddrPort(p, to)
	return err
}

// sessionFor finds which client sent a UDP packet. One device can hold several
// connections, which are told apart by the stream port each one asked for.
func (b *Bridge) sessionFor(from netip.AddrPort) *session {
	b.mu.Lock()
	defer b.mu.Unlock()
	var only *session
	n := 0
	for _, s := range b.sessions {
		if s.ip != from.Addr() || s.leaving.Load() {
			continue
		}
		if int(s.udpPort.Load()) == int(from.Port()) {
			return s
		}
		only = s
		n++
	}
	if n == 1 {
		return only
	}
	return nil
}

var registerText = []byte("client udp_register")

func (b *Bridge) fromClients(ctx context.Context, c *net.UDPConn) {
	buf := make([]byte, 65536)
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		s := b.sessionFor(from)
		if s == nil {
			continue
		}
		p := buf[:n]
		switch {
		case isVita(p):
			s.streamToRadio(p)
		case (n == 1 && p[0] == 0) || bytes.HasPrefix(p, registerText):
			// Some clients give their stream port by sending from it.
			if s.udpPort.CompareAndSwap(0, int32(from.Port())) {
				s.log.Info("client registered UDP port %d", from.Port())
			}
		}
	}
}

// LocalIPs lists this PC's private IPv4 addresses.
func LocalIPs() []string {
	out := []string{}
	each(func(p netip.Prefix, _ net.Interface) bool {
		out = append(out, p.Addr().String())
		return false
	})
	return out
}

func each(f func(netip.Prefix, net.Interface) bool) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr().Is4() && p.Addr().IsPrivate() && f(p, i) {
				return
			}
		}
	}
}

// ListenIP is the configured address, or the LAN address Windows uses to reach
// the internet.
func ListenIP(want string) (netip.Addr, error) {
	if want != "" {
		return netip.ParseAddr(want)
	}
	// Connecting a UDP socket sends nothing; it only picks the route.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		ip := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		c.Close()
		if ip.IsPrivate() {
			return ip, nil
		}
	}
	if l := LocalIPs(); len(l) > 0 {
		return netip.ParseAddr(l[0])
	}
	return netip.Addr{}, errors.New("this PC has no private LAN address")
}

// Listening reports whether the gateway itself has this client port open.
func (b *Bridge) Listening(port int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ports[port] != nil
}

// PortFree reports whether a client port could be opened now.
func PortFree(listenIP string, port int) bool {
	ip, err := ListenIP(listenIP)
	if err != nil {
		return true // cannot tell; Start will report it
	}
	for _, host := range []string{ip.String(), loopback.String(), "0.0.0.0"} {
		l, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}
