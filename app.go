package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/va3mw/SliceLink/internal/bridge"
	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/firewall"
	"github.com/va3mw/SliceLink/internal/logx"
	"github.com/va3mw/SliceLink/internal/netcheck"
	"github.com/va3mw/SliceLink/internal/smartlink"
)

// App is the Wails-bound facade over the SmartLink client and the gateway.
type App struct {
	ctx    context.Context
	log    *logx.Logger
	cfg    *config.Store
	link   *smartlink.Client
	bridge *bridge.Bridge
	net    *netcheck.Monitor
	hwnd   uintptr // main window, found on first use (window_windows.go)

	opMu sync.Mutex    // one start/stop at a time
	push chan struct{} // coalesces status updates

	logMu  sync.Mutex
	logBuf []logx.Entry

	firewall atomic.Pointer[firewall.Status] // last result, to log only changes
}

// Status is everything the window shows.
type Status struct {
	Config   config.Config    `json:"config"`
	Link     smartlink.Status `json:"link"`
	Gateway  bridge.Status    `json:"gateway"`
	LocalIPs []string         `json:"local_ips"`
	ClientIP string           `json:"client_ip"` // where clients connect, also while the gateway is off
	Internet string           `json:"internet"`  // unknown, up or down
	Version  string           `json:"version"`
}

func NewApp(l *logx.Logger, cfg *config.Store) *App {
	a := &App{log: l, cfg: cfg, net: netcheck.New(), push: make(chan struct{}, 1)}
	a.link = smartlink.New(smartlink.Options{
		AppID:    appID,
		Tokens:   smartlink.TokenStore{Path: filepath.Join(config.Dir(), "signin.dat")},
		Log:      l.Src("smartlink"),
		OnChange: a.changed,
		Retry:    func() bool { return a.cfg.Get().AutoReconnect },
	})
	a.bridge = bridge.New(bridge.Options{Log: l, Config: cfg, Link: a.link, OnChange: a.changed})
	l.OnEntry(func(e logx.Entry) {
		a.logMu.Lock()
		a.logBuf = append(a.logBuf, e)
		a.logMu.Unlock()
	})
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	go a.pump()
	go a.net.Run(ctx, func(state string) {
		if state == netcheck.Up {
			a.log.Log(logx.Info, "app", "internet is available")
			a.link.RetryNow()
		} else {
			a.log.Log(logx.Warn, "app", "no internet: none of the test sites can be reached")
		}
		a.changed()
	})
	c := a.cfg.Get()
	a.log.Log(logx.Info, "app", "gateway on: %v, auto reconnect: %v, %d client port(s), LAN addresses %s", c.Enabled, c.AutoReconnect, len(c.Ports), strings.Join(bridge.LocalIPs(), ", "))
	if !a.link.Resume() {
		a.log.Log(logx.Info, "app", "no saved SmartLink sign-in")
	}
	if c.Enabled {
		go a.restart()
	}
	go a.supervise(ctx)
	go a.startupChecks()
}

// supervise is auto reconnect for the local side; the SmartLink client retries
// by itself.
func (a *App) supervise(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		a.opMu.Lock()
		if c := a.cfg.Get(); c.Enabled && c.AutoReconnect && ctx.Err() == nil {
			a.bridge.Recover()
		}
		a.opMu.Unlock()
	}
}

// domReady puts the window back where it was last closed, then shows it.
func (a *App) domReady(ctx context.Context) {
	a.restoreWindow()
	runtime.WindowShow(ctx)
}

func (a *App) beforeClose(context.Context) bool {
	a.saveWindow()
	return false
}

func (a *App) shutdown(context.Context) {
	a.saveWindow() // also covers the restart after an update
	a.log.Log(logx.Info, "app", "shutting down")
	a.opMu.Lock() // kept, so auto reconnect cannot start the gateway again
	a.bridge.Stop()
	a.link.Close()
	a.log.Close()
}

func (a *App) changed() {
	select {
	case a.push <- struct{}{}:
	default:
	}
}

// pump sends status and log entries to the window, at most every 150 ms.
func (a *App) pump() {
	last := time.Time{}
	for range time.Tick(150 * time.Millisecond) {
		a.logMu.Lock()
		batch := a.logBuf
		a.logBuf = nil
		a.logMu.Unlock()
		if len(batch) > 0 {
			runtime.EventsEmit(a.ctx, "log", batch)
		}
		select {
		case <-a.push:
		default:
			if time.Since(last) < time.Second { // traffic counters
				continue
			}
		}
		last = time.Now()
		runtime.EventsEmit(a.ctx, "status", a.GetStatus())
	}
}

func (a *App) restart() error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.bridge.Start()
}

// ---- bound methods ----

func (a *App) GetStatus() Status {
	s := Status{Config: a.cfg.Get(), Link: a.link.Status(), Gateway: a.bridge.Status(), LocalIPs: bridge.LocalIPs(),
		Internet: a.net.State(), Version: version}
	s.ClientIP = s.Gateway.IP
	if s.ClientIP == "" { // gateway off: the address it would use
		if ip, err := bridge.ListenIP(s.Config.ListenIP); err == nil {
			s.ClientIP = ip.String()
		}
	}
	return s
}

func (a *App) GetLogs(since uint64) []logx.Entry { return a.log.Since(since) }

// Login signs in to SmartLink. The password goes only to the login service.
func (a *App) Login(email, password string) error {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return errors.New("enter your SmartLink email and password")
	}
	if err := a.link.Login(a.ctx, email, password); err != nil {
		return err
	}
	return a.save(func(c *config.Config) { c.Email = email })
}

// ConnectNow tries SmartLink again with the saved sign-in.
func (a *App) ConnectNow() {
	a.log.Log(logx.Info, "app", "connecting to SmartLink")
	a.link.Resume()
}

func (a *App) Logout() {
	a.link.Logout()
	a.log.Log(logx.Info, "app", "signed out of SmartLink")
}

// SelectRadio changes the radio; clients of the old one are disconnected.
func (a *App) SelectRadio(serial string) error {
	if a.cfg.Get().RadioSerial == serial {
		return nil
	}
	if err := a.save(func(c *config.Config) { c.RadioSerial = serial }); err != nil {
		return err
	}
	if a.cfg.Get().Enabled {
		return a.restart()
	}
	return nil
}

// SetEnabled turns the local gateway on or off.
func (a *App) SetEnabled(on bool) error {
	a.log.Log(logx.Info, "app", "gateway switched on: %v", on)
	if !on { // first, so auto reconnect does not undo it
		if err := a.save(func(c *config.Config) { c.Enabled = false }); err != nil {
			return err
		}
	}
	if on {
		if err := a.restart(); err != nil {
			return err
		}
	} else {
		a.opMu.Lock()
		a.bridge.Stop()
		a.opMu.Unlock()
	}
	return a.save(func(c *config.Config) { c.Enabled = on })
}

func (a *App) SetOptions(o config.Options) error {
	if err := o.Validate(); err != nil {
		return err
	}
	old := a.cfg.Get()
	if err := a.save(func(c *config.Config) { c.Options = o }); err != nil {
		return err
	}
	a.log.Log(logx.Info, "app", "settings: listen on %q, %d allowed client(s), auto reconnect %v", o.ListenIP, len(o.Allow), o.AutoReconnect)
	if o.AutoReconnect && a.link.Status().State == smartlink.Offline {
		a.link.Resume()
	}
	a.changed()
	if old.Enabled && old.ListenIP != o.ListenIP {
		return a.restart()
	}
	return nil
}

// extraPort is the first port suggested once 4992 is taken.
const extraPort = 14992

// SuggestPort returns a new client port with the first free number.
func (a *App) SuggestPort() config.Port {
	c := a.cfg.Get()
	used := func(n int) bool {
		return slices.ContainsFunc(c.Ports, func(p config.Port) bool { return p.Port == n })
	}
	n := config.DefaultPort
	// Other radio programs on this PC may want the ports near 4992.
	for ; used(n) || !bridge.PortFree(c.ListenIP, n); n++ {
		if n == config.DefaultPort {
			n = extraPort - 1
		}
		if n >= extraPort+200 {
			break
		}
	}
	return config.Port{Name: fmt.Sprintf("Client %d", len(c.Ports)+1), Port: n}
}

// CheckPort says why client i (-1 = a new one) cannot use a port, or "" if it
// can.
func (a *App) CheckPort(i, port int) string {
	c := a.cfg.Get()
	if port < 1024 || port > 65535 {
		return "Use a port from 1024 to 65535"
	}
	for j, p := range c.Ports {
		if j != i && p.Port == port {
			return fmt.Sprintf("Port %d is already used by %s", port, p.Name)
		}
	}
	if !a.bridge.Listening(port) && !bridge.PortFree(c.ListenIP, port) {
		return fmt.Sprintf("Port %d is in use by another program on this PC", port)
	}
	return ""
}

// SavePort changes client port i, or adds one when i is -1.
func (a *App) SavePort(i int, p config.Port) error {
	c := a.cfg.Get()
	if i < -1 || i >= len(c.Ports) {
		return errors.New("that client port no longer exists")
	}
	if (i < 0 || c.Ports[i].Port != p.Port) && !slices.ContainsFunc(c.Ports, func(x config.Port) bool { return x.Port == p.Port }) &&
		!bridge.PortFree(c.ListenIP, p.Port) {
		return fmt.Errorf("port %d is in use by another program", p.Port)
	}
	if i < 0 {
		c.Ports = append(c.Ports, p)
	} else {
		c.Ports[i] = p
	}
	return a.applyPorts(c.Ports)
}

// RemovePort deletes client port i and disconnects its clients.
func (a *App) RemovePort(i int) error {
	c := a.cfg.Get()
	if i < 0 || i >= len(c.Ports) {
		return errors.New("that client port no longer exists")
	}
	return a.applyPorts(slices.Delete(c.Ports, i, i+1))
}

func (a *App) applyPorts(ports []config.Port) error {
	if err := config.ValidatePorts(ports); err != nil {
		return err
	}
	if err := a.save(func(c *config.Config) { c.Ports = ports }); err != nil {
		return err
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.bridge.ApplyPorts()
	return nil
}

// AllowClient adds a refused client's address to the allowed list.
func (a *App) AllowClient(ip string) error {
	o := a.cfg.Get().Options
	if slices.Contains(o.Allow, ip) {
		return nil
	}
	o.Allow = append(o.Allow, ip)
	if err := a.SetOptions(o); err != nil {
		return err
	}
	a.log.Log(logx.Info, "app", "allowed client %s", ip)
	return nil
}

func (a *App) DisconnectClient(id int) { a.bridge.Kick(id) }

// ForgetCertificate lets the selected radio present a new certificate. The
// window offers it only after the radio was refused for a changed one.
func (a *App) ForgetCertificate() error {
	s := a.cfg.Get().RadioSerial
	a.log.Log(logx.Info, "app", "forgot the certificate of radio %s", s)
	if err := a.save(func(c *config.Config) { delete(c.Pins, s) }); err != nil {
		return err
	}
	if a.cfg.Get().Enabled {
		return a.restart() // also clears the error
	}
	return nil
}

func (a *App) OpenLogFolder() {
	if err := exec.Command("explorer", a.log.Dir()).Start(); err != nil {
		a.log.Log(logx.Warn, "app", "cannot open log folder %s: %v", a.log.Dir(), err)
	}
}

func (a *App) save(f func(c *config.Config)) error {
	err := a.cfg.Update(f)
	if err != nil {
		a.log.Log(logx.Error, "app", "%v", err)
	}
	a.changed()
	return err
}
