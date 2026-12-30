// Package smartlink signs in to FlexRadio SmartLink, keeps the account's radio
// list current and asks the server for one-time radio connection handles.
package smartlink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/va3mw/SliceLink/internal/logx"
)

const (
	defaultAuthURL = "https://frtest.auth0.com/oauth/token"
	defaultServer  = "smartlink.flexradio.com:443"
	appName        = "SliceLink"
	pingEvery      = 10 * time.Second
	connectWait    = 20 * time.Second
	maxLine        = 1 << 20
)

// errRejected means the login itself is no longer valid, so retrying is useless.
var errRejected = errors.New("sign-in rejected")

// State of the SmartLink connection, as shown in the window.
const (
	SignedOut  = "signed_out"
	Connecting = "connecting"
	Online     = "online"
	Offline    = "offline" // failed, and auto reconnect is off
)

type Options struct {
	AppID    string // identifies the app when signing in
	Tokens   TokenStore
	Log      *logx.Source
	OnChange func()
	Retry    func() bool // auto reconnect is on; nil = yes

	// Overridden by tests.
	AuthURL string
	Server  string
	TLS     *tls.Config
}

type Client struct {
	o    Options
	http *http.Client

	reqMu sync.Mutex // one connect request at a time: replies carry only the serial

	mu       sync.Mutex
	state    string
	lastErr  string
	callsign string
	publicIP string
	radios   []Radio
	refresh  string
	idToken  string // from a fresh sign-in, used once
	conn     net.Conn
	waitFor  string // serial of the pending connect request
	ready    chan string
	cancel   context.CancelFunc
	done     chan struct{}
	wake     chan struct{} // ends a retry wait early
}

func New(o Options) *Client {
	if o.AuthURL == "" {
		o.AuthURL = defaultAuthURL
	}
	if o.Server == "" {
		o.Server = defaultServer
	}
	return &Client{o: o, http: &http.Client{Timeout: 15 * time.Second}, state: SignedOut, wake: make(chan struct{}, 1)}
}

// RetryNow skips the rest of a retry wait, when the internet has come back.
func (c *Client) RetryNow() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Status is a snapshot for the UI.
type Status struct {
	State    string  `json:"state"`
	Error    string  `json:"error"`
	Callsign string  `json:"callsign"`
	Radios   []Radio `json:"radios"`
}

func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{c.state, c.lastErr, c.callsign, append([]Radio{}, c.radios...)}
}

// PublicIP is this site's address as the server sees it.
func (c *Client) PublicIP() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.publicIP
}

func (c *Client) Radio(serial string) (Radio, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.radios {
		if r.Serial == serial {
			return r, true
		}
	}
	return Radio{}, false
}

func (c *Client) changed() {
	if c.o.OnChange != nil {
		c.o.OnChange()
	}
}

func (c *Client) set(state string, err error) {
	c.mu.Lock()
	c.state, c.lastErr = state, ""
	if err != nil {
		c.lastErr = err.Error()
	}
	c.mu.Unlock()
	c.changed()
}

// Resume signs in with the saved refresh token, if there is one.
func (c *Client) Resume() bool {
	c.stop()
	t := c.o.Tokens.Load()
	if t == "" {
		return false
	}
	c.mu.Lock()
	c.refresh = t
	c.mu.Unlock()
	c.start()
	return true
}

// Login signs in with a password. The password is sent only to the login
// service and is not kept.
func (c *Client) Login(ctx context.Context, email, password string) error {
	c.stop()
	t, err := c.token(ctx, map[string]string{
		"grant_type": "http://auth0.com/oauth/grant-type/password-realm",
		"realm":      "Username-Password-Authentication",
		"username":   email,
		"password":   password,
		"scope":      "openid email given_name family_name profile picture offline_access",
	})
	if err != nil {
		c.set(SignedOut, err)
		return err
	}
	c.keep(t)
	c.mu.Lock()
	c.idToken = t.ID
	c.mu.Unlock()
	c.start()
	return nil
}

// Logout forgets the saved sign-in.
func (c *Client) Logout() {
	c.stop()
	c.o.Tokens.Clear()
	c.mu.Lock()
	c.refresh, c.idToken, c.callsign, c.radios = "", "", "", nil
	c.mu.Unlock()
	c.set(SignedOut, nil)
}

// Close stops without forgetting the sign-in.
func (c *Client) Close() { c.stop() }

func (c *Client) start() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.mu.Lock()
	c.cancel, c.done = cancel, done
	c.mu.Unlock()
	go func() {
		defer close(done)
		c.run(ctx)
	}()
}

func (c *Client) stop() {
	c.mu.Lock()
	cancel, done := c.cancel, c.done
	c.cancel, c.done = nil, nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

type tokens struct {
	ID      string `json:"id_token"`
	Refresh string `json:"refresh_token"`
}

func (c *Client) keep(t tokens) {
	if t.Refresh == "" {
		return
	}
	c.mu.Lock()
	c.refresh = t.Refresh
	c.mu.Unlock()
	if err := c.o.Tokens.Save(t.Refresh); err != nil {
		c.o.Log.Warn("sign-in will not be remembered: %v", err)
	}
}

func (c *Client) token(ctx context.Context, body map[string]string) (t tokens, err error) {
	id := c.o.AppID
	if id == "" {
		return t, errors.New("this copy of SliceLink was built without SmartLink sign-in")
	}
	body["client_id"] = id
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.o.AuthURL, bytes.NewReader(b))
	if err != nil {
		return t, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return t, fmt.Errorf("login service: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLine))
	if err != nil {
		return t, fmt.Errorf("login service: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Desc string `json:"error_description"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Desc == "" {
			e.Desc = resp.Status
		}
		switch resp.StatusCode {
		case 400, 401, 403:
			return t, fmt.Errorf("%w: %s", errRejected, e.Desc)
		}
		return t, fmt.Errorf("login service: %s", e.Desc)
	}
	if err := json.Unmarshal(data, &t); err != nil || t.ID == "" {
		return t, errors.New("login service sent no ID token")
	}
	return t, nil
}

func (c *Client) run(ctx context.Context) {
	delay := time.Second
	for {
		c.set(Connecting, nil)
		began := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errRejected) {
			c.o.Log.Error("%v; sign in again", err)
			c.o.Tokens.Clear()
			c.mu.Lock()
			c.refresh = ""
			c.mu.Unlock()
			c.set(SignedOut, err)
			return
		}
		if c.o.Retry != nil && !c.o.Retry() {
			c.o.Log.Warn("SmartLink server: %v; auto reconnect is off", err)
			c.set(Offline, err)
			return
		}
		if time.Since(began) > time.Minute {
			delay = time.Second
		}
		c.o.Log.Warn("SmartLink server: %v; retrying in %s", err, delay)
		c.set(Connecting, err)
		select { // forget a wake-up from before this failure
		case <-c.wake:
		default:
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
			delay = time.Second
			continue
		case <-time.After(delay):
		}
		delay = min(delay*2, time.Minute)
	}
}

// session is one connection to the SmartLink server, until it fails.
func (c *Client) session(ctx context.Context) error {
	c.mu.Lock()
	id, refresh := c.idToken, c.refresh
	c.idToken = ""
	c.mu.Unlock()
	if id == "" {
		t, err := c.token(ctx, map[string]string{"grant_type": "refresh_token", "refresh_token": refresh})
		if err != nil {
			return err
		}
		c.keep(t)
		id = t.ID
	}

	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, err := (&tls.Dialer{Config: c.o.TLS}).DialContext(dctx, "tcp", c.o.Server)
	cancel()
	if err != nil {
		return err
	}
	stopClose := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopClose()
	defer conn.Close()
	c.o.Log.Debug("secure connection to the SmartLink server; registering")

	if err := send(conn, fmt.Sprintf("application register name=%s platform=%s token=%s", appName, runtime.GOOS, id)); err != nil {
		return err
	}
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.conn = nil
		c.mu.Unlock()
	}()
	c.set(Online, nil)
	c.o.Log.Info("connected to the SmartLink server")

	quit := make(chan struct{})
	defer close(quit)
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				if send(conn, "ping from client") != nil {
					conn.Close()
					return
				}
			}
		}
	}()

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), maxLine)
	for {
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return err
			}
			return errors.New("connection closed by the server")
		}
		if err := c.message(strings.TrimSpace(sc.Text())); err != nil {
			return err
		}
	}
}

func (c *Client) message(msg string) error {
	switch {
	case strings.HasPrefix(msg, "radio list"):
		radios := parseRadioList(strings.TrimPrefix(msg, "radio list"))
		c.mu.Lock()
		old := c.radios
		c.radios = radios
		c.mu.Unlock()
		c.logRadios(old, radios)
		c.changed()
	case strings.HasPrefix(msg, "radio connect_ready"):
		kv := parseKV(msg)
		c.mu.Lock()
		if c.ready != nil && kv["serial"] == c.waitFor && kv["handle"] != "" {
			c.ready <- kv["handle"] // buffered, and cleared so it is sent once
			c.ready = nil
		}
		c.mu.Unlock()
	case strings.HasPrefix(msg, "application info"):
		c.mu.Lock()
		c.publicIP = parseKV(msg)["public_ip"]
		c.mu.Unlock()
	case strings.HasPrefix(msg, "application user_settings"):
		c.mu.Lock()
		c.callsign = parseKV(msg)["callsign"]
		c.mu.Unlock()
		c.changed()
	case strings.HasPrefix(msg, "application registration_invalid"):
		return fmt.Errorf("%w: SmartLink refused the registration", errRejected)
	}
	return nil
}

// logRadios records what changed in the radio list.
func (c *Client) logRadios(old, now []Radio) {
	line := func(r Radio) string {
		return fmt.Sprintf("%s %s %q firmware %s, %s, TLS port %d, UDP port %d", r.Model, r.Serial, r.Nickname, r.Version, r.Status, r.TLSPort, r.UDPPort)
	}
	was := map[string]string{}
	for _, r := range old {
		was[r.Serial] = line(r)
	}
	for _, r := range now {
		if l := line(r); was[r.Serial] != l {
			c.o.Log.Info("radio %s", l)
		}
		delete(was, r.Serial)
	}
	for _, l := range was {
		c.o.Log.Warn("radio went offline: %s", l)
	}
	if len(now) == 0 {
		c.o.Log.Warn("SmartLink lists no radios for this account")
	}
}

// ConnectHandle asks the server to prepare the radio for a new connection and
// returns the one-time handle that proves it to the radio. If ctx ends first,
// the answer is still awaited in the background, so that it cannot be taken
// for the answer to the next request.
func (c *Client) ConnectHandle(ctx context.Context, serial string) (string, error) {
	type result struct {
		handle string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		h, err := c.connectHandle(serial)
		ch <- result{h, err}
	}()
	select {
	case r := <-ch:
		return r.handle, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Client) connectHandle(serial string) (string, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	ready := make(chan string, 1)
	c.mu.Lock()
	conn := c.conn
	c.waitFor, c.ready = serial, ready
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.ready = nil
		c.mu.Unlock()
	}()
	if conn == nil {
		return "", errors.New("not connected to the SmartLink server")
	}
	if err := send(conn, "application connect serial="+serial+" hole_punch_port=0"); err != nil {
		return "", err
	}
	select {
	case h := <-ready:
		return h, nil
	case <-time.After(connectWait):
		// A late reply names only the radio, so it could be taken for the answer
		// to the next request. Drop this server connection instead.
		conn.Close()
		return "", errors.New("SmartLink did not answer the connection request")
	}
}

func send(conn net.Conn, line string) error {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := io.WriteString(conn, line+"\n")
	return err
}
