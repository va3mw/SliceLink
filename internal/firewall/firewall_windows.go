package firewall

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

const (
	ruleName    = "SliceLink"
	inbound     = 1
	actionBlock = 0
	actionAllow = 1
	policyFixed = 1 // NET_FW_MODIFY_STATE_GP_OVERRIDE
)

// Read reads the firewall's settings for the network that has the address ip.
func Read(ip netip.Addr) (p Policy, err error) {
	err = withCOM(func() error {
		p.Network = networkType(ip)
		fw, err := create("HNetCfg.FwPolicy2")
		if err != nil {
			return err
		}
		defer fw.Release()
		if p.Network == 0 {
			// Not known for this address, but clear if every network is the same type.
			if t := number(fw, "CurrentProfileTypes"); t == Domain || t == Private || t == Public {
				p.Network = t
			} else {
				return nil
			}
		}
		if p.On, err = flag(fw, "FirewallEnabled", p.Network); err != nil {
			return err
		}
		if p.BlockAll, err = flag(fw, "BlockAllInboundTraffic", p.Network); err != nil {
			return err
		}
		p.Managed = number(fw, "LocalPolicyModifyState") == policyFixed
		return eachRule(fw, func(r *ole.IDispatch) error {
			p.Rules = append(p.Rules, Rule{App: text(r, "ApplicationName"),
				Limited: limited(r), Allow: number(r, "Action") == actionAllow, Protocol: number(r, "Protocol"), Ports: text(r, "LocalPorts"), Networks: number(r, "Profiles")})
			return nil
		})
	})
	return p, err
}

// limited reports whether an allow rule may not apply to this program or its
// clients. Windows has dozens of rules for "any program" that are really for
// one Store app, and VPNs add some for their own address.
func limited(r *ole.IDispatch) bool {
	for _, name := range []string{"serviceName", "LocalAppPackageId", "LocalUserOwner", "LocalUserAuthorizedList", "RemoteUserAuthorizedList", "RemoteMachineAuthorizedList"} {
		if text(r, name) != "" {
			return true
		}
	}
	if a := text(r, "LocalAddresses"); a != "" && a != "*" {
		return true
	}
	// A rule for the program itself may well name the client's address.
	if a := text(r, "RemoteAddresses"); text(r, "ApplicationName") == "" && a != "" && a != "*" && a != "LocalSubnet" {
		return true
	}
	return isSet(r, "Interfaces")
}

// Allow lets devices on the local network connect to app on private networks.
// Rules that block app there are switched off, not deleted. It needs an
// administrator.
func Allow(app string) error {
	return withCOM(func() error {
		fw, err := create("HNetCfg.FwPolicy2")
		if err != nil {
			return err
		}
		defer fw.Release()
		exists := false
		err = eachRule(fw, func(r *ole.IDispatch) error {
			if !(Rule{App: text(r, "ApplicationName")}).isFor(app) || number(r, "Profiles")&Private == 0 {
				return nil
			}
			if number(r, "Action") == actionBlock {
				return put(r, "Enabled", false)
			}
			exists = exists || text(r, "Name") == ruleName
			return nil
		})
		if err != nil || exists {
			return err
		}
		r, err := newRule(app)
		if err != nil {
			return err
		}
		defer r.Release()
		rules, err := oleutil.GetProperty(fw, "Rules")
		if err != nil {
			return err
		}
		defer rules.Clear()
		if _, err = oleutil.CallMethod(rules.ToIDispatch(), "Add", r); err != nil {
			return fmt.Errorf("Windows did not accept the firewall rule: %w", err)
		}
		return nil
	})
}

func newRule(app string) (*ole.IDispatch, error) {
	r, err := create("HNetCfg.FWRule")
	if err != nil {
		return nil, err
	}
	for _, p := range []struct {
		name  string
		value any
	}{
		{"Name", ruleName},
		{"Description", "Lets a Morconi or other device on the local network connect to SliceLink."},
		{"ApplicationName", app},
		{"Protocol", anyProtocol},
		{"Direction", inbound},
		{"Profiles", Private},
		{"RemoteAddresses", "LocalSubnet"},
		{"Action", actionAllow},
		{"Enabled", true},
	} {
		if err := put(r, p.name, p.value); err != nil {
			r.Release()
			return nil, err
		}
	}
	return r, nil
}

// networkType asks Windows for the type of the network that has the address
// ip: a PC can be on a private network and a VPN marked as public.
func networkType(ip netip.Addr) int {
	index := 0
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr() == ip {
				index = i.Index
			}
		}
	}
	if index == 0 {
		return 0
	}
	locator, err := create("WbemScripting.SWbemLocator")
	if err != nil {
		return 0
	}
	defer locator.Release()
	wmi, err := oleutil.CallMethod(locator, "ConnectServer", nil, `root\StandardCimv2`)
	if err != nil {
		return 0
	}
	defer wmi.Clear()
	found, err := oleutil.CallMethod(wmi.ToIDispatch(), "ExecQuery", fmt.Sprintf("SELECT NetworkCategory FROM MSFT_NetConnectionProfile WHERE InterfaceIndex=%d", index))
	if err != nil {
		return 0
	}
	defer found.Clear()
	kind := 0
	_ = oleutil.ForEach(found.ToIDispatch(), func(v *ole.VARIANT) error {
		defer v.Clear()
		switch number(v.ToIDispatch(), "NetworkCategory") {
		case 0:
			kind = Public
		case 1:
			kind = Private
		case 2:
			kind = Domain
		}
		return nil
	})
	return kind
}

// eachRule calls f with every enabled rule for incoming connections.
func eachRule(fw *ole.IDispatch, f func(*ole.IDispatch) error) error {
	rules, err := oleutil.GetProperty(fw, "Rules")
	if err != nil {
		return err
	}
	defer rules.Clear()
	return oleutil.ForEach(rules.ToIDispatch(), func(v *ole.VARIANT) error {
		defer v.Clear()
		r := v.ToIDispatch()
		if r == nil || number(r, "Direction") != inbound {
			return nil
		}
		if on, err := flag(r, "Enabled"); err != nil || !on {
			return nil
		}
		return f(r)
	})
}

// withCOM runs f on a thread set up for COM.
func withCOM(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		var e *ole.OleError
		if !errors.As(err, &e) || e.Code() != 1 { // S_FALSE: already set up
			return err
		}
	}
	defer ole.CoUninitialize()
	return f()
}

func create(name string) (*ole.IDispatch, error) {
	u, err := oleutil.CreateObject(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer u.Release()
	return u.QueryInterface(ole.IID_IDispatch)
}

func put(o *ole.IDispatch, name string, value any) error {
	if _, err := oleutil.PutProperty(o, name, value); err != nil {
		return fmt.Errorf("cannot set the firewall rule's %s: %w", name, err)
	}
	return nil
}

func number(o *ole.IDispatch, name string) int {
	v, err := oleutil.GetProperty(o, name)
	if err != nil {
		return 0
	}
	defer v.Clear()
	switch n := v.Value().(type) {
	case int32:
		return int(n)
	case int64:
		return int(n)
	case uint32:
		return int(n)
	}
	return 0
}

func text(o *ole.IDispatch, name string) string {
	v, err := oleutil.GetProperty(o, name)
	if err != nil {
		return ""
	}
	defer v.Clear()
	return v.ToString()
}

func isSet(o *ole.IDispatch, name string) bool {
	v, err := oleutil.GetProperty(o, name)
	if err != nil {
		return false
	}
	defer v.Clear()
	return v.VT != ole.VT_EMPTY && v.VT != ole.VT_NULL
}

func flag(o *ole.IDispatch, name string, args ...any) (bool, error) {
	v, err := oleutil.GetProperty(o, name, args...)
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", name, err)
	}
	defer v.Clear()
	b, _ := v.Value().(bool)
	return b, nil
}
