package bridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/va3mw/SliceLink/internal/logx"
)

const (
	greetingWait = 15 * time.Second
	writeWait    = 10 * time.Second
	lineBuffer   = 64 << 10
	maxLine      = 4 << 20
	registerFast = 50 * time.Millisecond
	registerSlow = 5 * time.Second
	udpWarnAfter = 10 * time.Second
	reachFor     = 45 * time.Second // how long a waiting client is held while retrying
	leaveWait    = 2 * time.Second
)

var errCertChanged = errors.New("the radio's certificate has changed; if you know why (new firmware or a replaced radio), accept the new one")

// session is one local client and its own SmartLink connection to the radio.
type session struct {
	b     *Bridge
	id    int
	port  int // client port it came in on
	log   *logx.Source
	local *net.TCPConn
	ip    netip.Addr // client address
	start time.Time

	cancel context.CancelCauseFunc

	localW sync.Mutex // the gateway answers some commands itself
	remote *tls.Conn  // to the radio
	udp    *net.UDPConn

	radioUDP netip.AddrPort // the radio's public stream port

	mu      sync.Mutex
	state   string
	handle  string
	keyed   map[string]keying // transmissions this client started, by kind
	cwIndex int64             // last CW event number
	ipSeq   map[uint64]bool   // pending "client ip" requests

	udpPort  atomic.Int32 // where the client wants its streams
	udpUp    atomic.Bool  // a stream packet has arrived from the radio
	udpLast  atomic.Int64 // when the last one arrived (Unix ms)
	leaving  atomic.Bool  // the session is closing
	accepted atomic.Bool  // the radio has greeted this client

	toRadio, toClient   atomic.Uint64 // command bytes
	udpToRadio, udpToCl atomic.Uint64 // stream bytes
	udpDropped          atomic.Uint64
	rtt                 rtt
}

func (s *session) setState(v string) {
	s.mu.Lock()
	s.state = v
	s.mu.Unlock()
	s.b.changed()
}

// run connects to the radio, relays until either side ends, then leaves both
// cleanly. It returns the reason the session ended.
func (s *session) run(ctx context.Context, serial string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer s.local.Close()

	// Notice a client that vanished (Wi-Fi or power lost) in about 11 seconds:
	// the radio still sees a healthy connection from the gateway.
	_ = s.local.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3})
	_ = s.local.SetNoDelay(true)

	// Reading starts at once, so a client that gives up while the radio is
	// still being reached is noticed. Nothing is forwarded until ready.
	ready, clientDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(clientDone)
		cancel(s.fromClient(ctx, ready))
	}()
	endClient := func() {
		_ = s.local.SetReadDeadline(time.Unix(1, 0))
		<-clientDone
	}

	handle, radioIP, err := s.reach(ctx, serial)
	if err != nil {
		if c := context.Cause(ctx); c != nil {
			err = c
		}
		cancel(err)
		endClient()
		return err
	}
	defer s.remote.Close()
	if s.udp, err = net.ListenUDP("udp", nil); err != nil {
		cancel(err)
		endClient()
		return err
	}
	defer s.udp.Close()
	_ = s.udp.SetReadBuffer(4 << 20)

	greeted, radioDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(radioDone)
		s.fromRadio(cancel, greeted)
	}()

	var streams sync.WaitGroup
	if err := s.writeRemote(fmt.Appendf(nil, "C%d|wan validate handle=%s\n", validateSeq, handle)); err != nil {
		cancel(fmt.Errorf("radio: %w", err))
	}
	select {
	case <-greeted:
		s.setState(stateConnected)
		s.log.Info("connected to the radio after %s, client handle 0x%s", time.Since(s.start).Round(time.Millisecond), s.clientHandle())
		streams.Add(2)
		go func() { defer streams.Done(); s.registerUDP(ctx) }()
		go func() { defer streams.Done(); s.streamsFromRadio(ctx, radioIP) }()
		close(ready)
	case <-ctx.Done():
	case <-time.After(greetingWait):
		cancel(errors.New("the radio did not accept the connection"))
	}

	// Leave in order, whoever ended the session.
	<-ctx.Done()
	s.setState("Closing")
	_ = s.remote.SetWriteDeadline(time.Now().Add(leaveWait))
	s.leaving.Store(true)
	endClient() // so no client command can follow the unkey
	s.udp.Close()
	streams.Wait()
	s.unkey()
	s.goodbye(radioDone)
	_ = s.local.CloseWrite()
	return context.Cause(ctx)
}

// goodbye tells the radio this client is leaving, lets it close its side, and
// only then closes the socket. The radio frees the client's slot at once
// instead of waiting for a timeout.
func (s *session) goodbye(radioDone <-chan struct{}) {
	err := s.writeRemote([]byte{0x04, '\n'})
	if err == nil {
		err = s.remote.CloseWrite()
	}
	if err != nil {
		s.log.Debug("could not say goodbye to the radio: %v", err)
		s.remote.Close()
		<-radioDone
		return
	}
	select {
	case <-radioDone:
		s.log.Debug("the radio closed its side")
	case <-time.After(leaveWait):
		s.log.Debug("the radio did not close its side in time")
	}
	s.remote.Close()
	<-radioDone
}

// reach gets a connection handle and opens TLS to the radio. With auto
// reconnect on, passing trouble (no internet, SmartLink restarting) is retried
// while the client waits.
func (s *session) reach(ctx context.Context, serial string) (handle string, ip netip.Addr, err error) {
	began, wait := time.Now(), time.Second
	for try := 1; ; try++ {
		handle, ip, err = s.reachOnce(ctx, serial)
		var p permanent
		if err == nil || ctx.Err() != nil || errors.As(err, &p) || !s.b.o.Config.Get().AutoReconnect || time.Since(began)+wait > reachFor {
			return handle, ip, err
		}
		s.log.Warn("attempt %d to reach the radio failed: %v; trying again in %s", try, err, wait)
		s.setState("Retrying")
		select {
		case <-ctx.Done():
			return "", ip, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 8*time.Second)
	}
}

// permanent marks an error that trying again will not fix.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

func (s *session) reachOnce(ctx context.Context, serial string) (string, netip.Addr, error) {
	var ip netip.Addr
	radio, ok := s.b.o.Link.Radio(serial)
	if !ok {
		return "", ip, errors.New("the selected radio is not in the SmartLink list")
	}
	if !radio.Reachable() {
		return "", ip, permanent{errors.New("the radio site has no port forwarding or UPnP, which SmartLink needs here")}
	}
	ip, err := netip.ParseAddr(radio.PublicIP)
	if err != nil {
		return "", ip, fmt.Errorf("bad radio address: %w", err)
	}
	if radio.PublicIP == s.b.o.Link.PublicIP() {
		s.log.Warn("the radio is behind the same internet address as this PC; this works only if the router supports NAT loopback")
	}

	s.setState("Requesting")
	t := time.Now()
	handle, err := s.b.o.Link.ConnectHandle(ctx, serial)
	if err != nil {
		return "", ip, err
	}
	s.log.Debug("SmartLink gave a connection handle in %s", time.Since(t).Round(time.Millisecond))

	s.setState("Connecting")
	t = time.Now()
	dctx, cancel := context.WithTimeout(ctx, greetingWait)
	defer cancel()
	c, err := s.dial(dctx, serial, netip.AddrPortFrom(ip, uint16(radio.TLSPort)))
	if err != nil {
		if errors.Is(err, errCertChanged) {
			return "", ip, permanent{errCertChanged}
		}
		return "", ip, fmt.Errorf("radio: %w", err)
	}
	s.log.Debug("secure connection to %s on port %d in %s", radio.Model, radio.TLSPort, time.Since(t).Round(time.Millisecond))
	s.remote = c.(*tls.Conn)
	s.radioUDP = netip.AddrPortFrom(ip, uint16(radio.UDPPort))
	return handle, ip, nil
}

// summary describes a finished session for the log.
func (s *session) summary() string {
	return fmt.Sprintf("after %s; commands %d bytes out, %d in; streams %d bytes out, %d in, %d packets dropped; %s",
		time.Since(s.start).Round(time.Second), s.toRadio.Load(), s.toClient.Load(), s.udpToRadio.Load(), s.udpToCl.Load(), s.udpDropped.Load(), &s.rtt)
}

func (s *session) clientHandle() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handle
}

// dial opens TLS to the radio. Its certificate is self-signed, so it is
// remembered on first use and must be the same from then on.
func (s *session) dial(ctx context.Context, serial string, addr netip.AddrPort) (net.Conn, error) {
	d := tls.Dialer{
		NetDialer: &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 4}},
		Config: &tls.Config{
			InsecureSkipVerify: true, // replaced by the check below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("the radio sent no certificate")
				}
				sum := sha256.Sum256(raw[0])
				return s.b.checkPin(serial, hex.EncodeToString(sum[:]))
			},
		},
	}
	return d.DialContext(ctx, "tcp", addr.String())
}

func (s *session) writeRemote(b []byte) error {
	if !s.leaving.Load() { // the leaving sequence has its own, shorter limit
		_ = s.remote.SetWriteDeadline(time.Now().Add(writeWait))
	}
	_, err := s.remote.Write(b)
	return err
}

func (s *session) writeLocal(b []byte) error {
	s.localW.Lock()
	defer s.localW.Unlock()
	_ = s.local.SetWriteDeadline(time.Now().Add(writeWait))
	n, err := s.local.Write(b)
	s.toClient.Add(uint64(n))
	return err
}

// readLine returns one line including its newline. The slice is only valid
// until the next call.
func readLine(r *bufio.Reader, spill *[]byte) ([]byte, error) {
	b, err := r.ReadSlice('\n')
	if err == nil {
		return b, nil
	}
	*spill = (*spill)[:0]
	for errors.Is(err, bufio.ErrBufferFull) {
		*spill = append(*spill, b...)
		if len(*spill) > maxLine {
			return nil, errors.New("line too long")
		}
		b, err = r.ReadSlice('\n')
	}
	if err != nil {
		return nil, err // an unfinished last line is dropped, never forwarded
	}
	*spill = append(*spill, b...)
	return *spill, nil
}

func (s *session) fromClient(ctx context.Context, ready <-chan struct{}) error {
	r := bufio.NewReaderSize(s.local, lineBuffer)
	if _, err := r.Peek(1); err != nil {
		return clientError(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	var spill []byte
	for first := true; ; first = false {
		line, err := readLine(r, &spill)
		if err != nil {
			return clientError(err)
		}
		// A web page can make a browser on an allowed PC connect here, and
		// would otherwise get its text to the radio as commands.
		if first && bytes.Contains(line, []byte(" HTTP/1.")) {
			return errWebRequest
		}
		if s.log.TrafficOn() {
			s.log.Traffic("> %s", strings.TrimRight(string(line), "\r\n"))
		}
		if c, ok := parseCommand(line); ok {
			if port, ok := c.udpPort(); ok {
				// SmartLink has no "client udpport": the radio streams to the
				// gateway, which passes the packets on to this port.
				s.udpPort.Store(int32(port))
				s.log.Info("client wants its streams on UDP port %d", port)
				if err := s.writeLocal([]byte(fmt.Sprintf("R%d|0|\n", c.seq))); err != nil {
					return fmt.Errorf("client: %w", err)
				}
				continue
			}
			s.note(c)
			if c.timed() {
				s.rtt.send(c.seq, time.Now())
			}
		}
		if err := s.writeRemote(line); err != nil {
			return fmt.Errorf("radio: %w", err)
		}
		s.toRadio.Add(uint64(len(line)))
	}
}

func clientError(err error) error {
	switch {
	case errors.Is(err, io.EOF):
		return errClientClosed
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, wsaReset):
		return errClientReset
	case errors.Is(err, os.ErrDeadlineExceeded):
		return err // the session is already closing
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, wsaTimedOut):
		return errClientSilent
	}
	return fmt.Errorf("lost the client: %w", err)
}

// Windows' "connection reset by peer" and "connection timed out".
const (
	wsaReset    = syscall.Errno(10054)
	wsaTimedOut = syscall.Errno(10060)
)

// note remembers what the gateway must act on later.
func (s *session) note(c command) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.isClientIP() {
		s.ipSeq[c.seq] = true
	}
	k, ok := c.keying()
	if !ok {
		return
	}
	if k.index > 0 {
		// Each CW event arrives several times and out of order, over UDP and
		// TCP. Only a newer one counts; a big step back is a new count.
		if back := s.cwIndex - k.index; back >= 0 && back < 100 {
			return
		}
		s.cwIndex = k.index
	}
	if k.on {
		s.keyed[k.what] = k
	} else {
		delete(s.keyed, k.what)
	}
}

// unkey ends any transmission this client started and did not end itself.
func (s *session) unkey() {
	s.mu.Lock()
	keyed, index := s.keyed, s.cwIndex
	s.keyed = map[string]keying{}
	s.mu.Unlock()
	n := validateSeq
	for _, what := range keyKinds {
		k, ok := keyed[what]
		if !ok {
			continue
		}
		for _, undo := range k.undo(index) {
			n++
			s.log.Warn("the session ended while transmitting: sending %q", undo)
			if err := s.writeRemote([]byte(fmt.Sprintf("C%d|%s\n", n, undo))); err != nil {
				s.log.Error("could not send %q: %v", undo, err)
			}
		}
		index++
	}
}

// fromRadio passes the radio's lines to the client. After the session has ended
// it keeps reading, without passing on, until the radio closes its side.
func (s *session) fromRadio(cancel context.CancelCauseFunc, greeted chan struct{}) {
	r := bufio.NewReaderSize(s.remote, lineBuffer)
	var spill []byte
	for {
		line, err := readLine(r, &spill)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("the radio closed the connection")
			} else {
				err = fmt.Errorf("lost the radio: %w", err)
			}
			cancel(err)
			return
		}
		if s.log.TrafficOn() {
			s.log.Traffic("< %s", strings.TrimRight(string(line), "\r\n"))
		}
		if seq, code, ok := parseReply(line); ok {
			if seq == validateSeq {
				if c, err := strconv.ParseUint(code, 16, 32); err != nil || c != 0 {
					cancel(fmt.Errorf("the radio refused the SmartLink handle (code %s)", code))
				}
				continue // the client did not ask for this
			}
			s.rtt.reply(seq, time.Now())
			s.mu.Lock()
			isIP := s.ipSeq[seq]
			delete(s.ipSeq, seq)
			s.mu.Unlock()
			if isIP {
				// The radio reports this site's public address. A LAN client
				// expects its own.
				line = []byte(fmt.Sprintf("R%d|%s|%s\n", seq, code, s.ip))
			}
		}
		if h, ok := parseHandle(line); ok && greeted != nil {
			s.mu.Lock()
			s.handle = h
			s.mu.Unlock()
			s.accepted.Store(true) // before the client hears it, as it may send at once
			close(greeted)
			greeted = nil
		} else if greeted != nil && line[0] == 'V' {
			s.log.Info("radio protocol version %s", strings.TrimSpace(string(line[1:])))
		}
		if s.leaving.Load() {
			continue
		}
		if err := s.writeLocal(line); err != nil {
			cancel(fmt.Errorf("lost the client: %w", err))
		}
	}
}

// registerUDP tells the radio where to send streams, quickly until the first
// packet arrives and then often enough to hold the router's mapping open.
func (s *session) registerUDP(ctx context.Context) {
	msg := []byte("client udp_register handle=0x" + s.clientHandle())
	began, warned, quiet := time.Now(), false, false
	for {
		_, err := s.udp.WriteToUDPAddrPort(msg, s.radioUDP)
		if err != nil && ctx.Err() == nil {
			s.log.Debug("UDP registration: %v", err)
		}
		wait := registerFast
		if s.udpUp.Load() {
			wait = registerSlow
			// Streams also stop when the client turns them off, so this is a
			// note for troubleshooting, not a fault.
			if idle := time.Since(time.UnixMilli(s.udpLast.Load())) > udpWarnAfter; idle != quiet {
				if quiet = idle; quiet {
					s.log.Info("no stream packets from the radio for %s", udpWarnAfter)
				} else {
					s.log.Info("stream packets are arriving again")
				}
			}
		} else if time.Since(began) > udpWarnAfter {
			wait = time.Second
			if !warned && s.udpPort.Load() != 0 { // a CW interface never asks for streams
				warned = true
				s.log.Warn("no stream packets from the radio yet; if audio, meters or the panadapter are missing, check the UDP port forward at the radio")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *session) streamsFromRadio(ctx context.Context, radioIP netip.Addr) {
	buf := make([]byte, 65536)
	for {
		n, from, err := s.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue // Windows reports ICMP errors here; the socket still works
		}
		if from.Addr().Unmap() != radioIP || !isVita(buf[:n]) {
			continue
		}
		s.udpLast.Store(time.Now().UnixMilli())
		if s.udpUp.CompareAndSwap(false, true) {
			s.log.Info("streams are arriving from the radio")
		}
		port := s.udpPort.Load()
		if port == 0 {
			if s.udpDropped.Add(1) == 1 {
				s.log.Warn("the radio is sending streams but the client has not said which UDP port to use")
			}
			continue
		}
		if s.b.sendStream(buf[:n], netip.AddrPortFrom(s.ip, uint16(port))) != nil {
			s.udpDropped.Add(1)
			continue
		}
		s.udpToCl.Add(uint64(n))
	}
}

// streamToRadio forwards a client's stream packet (transmit audio).
func (s *session) streamToRadio(b []byte) {
	if !s.accepted.Load() {
		return
	}
	if c, ok := cwStream(b); ok {
		if s.log.TrafficOn() {
			s.log.Traffic("> (UDP) %s", c.text)
		}
		s.note(c)
	}
	if _, err := s.udp.WriteToUDPAddrPort(b, s.radioUDP); err == nil {
		s.udpToRadio.Add(uint64(len(b)))
	}
}

const stateConnected = "Connected"

var (
	errWebRequest   = errors.New("refused a web request; this port is only for radio clients")
	errClientClosed = errors.New("the client disconnected")
	errClientReset  = errors.New("the client dropped the connection")
	errClientSilent = errors.New("the client stopped responding (its power or network was lost)")
)
