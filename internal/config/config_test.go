package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := []Options{{}, {ListenIP: "192.168.1.2", Allow: []string{" 192.168.1.9 ", "", "192.168.1.0/24"}}}
	for _, o := range ok {
		if err := o.Validate(); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	bad := []Options{{ListenIP: "0.0.0.0"}, {ListenIP: "8.8.8.8"}, {Allow: []string{"0.0.0.0/0"}}, {Allow: []string{"morconi"}}}
	for _, o := range bad {
		if o.Validate() == nil {
			t.Errorf("%+v was accepted", o)
		}
	}
}

func TestValidatePorts(t *testing.T) {
	if err := ValidatePorts([]Port{{"A", 4992}, {"B", 4994}}); err != nil {
		t.Error(err)
	}
	for _, p := range [][]Port{
		{{"A", 4992}, {"B", 4992}}, {{"A", 80}}, {{" ", 4992}},
	} {
		if ValidatePorts(p) == nil {
			t.Errorf("%+v was accepted", p)
		}
	}
}

// Settings saved by 0.1.0 had one port and no list.
func TestLoadsOldSettings(t *testing.T) {
	f := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(f, []byte(`{"enabled":true,"radio_serial":"1-2","port":4992,"announce":true,"allow":["192.168.1.9"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadFrom(f).Get()
	if !c.Enabled || c.RadioSerial != "1-2" || len(c.Allow) != 1 || len(c.Ports) != 1 || c.Ports[0].Port != 4992 {
		t.Fatalf("%+v", c)
	}
}

// Up to 0.3.1 each port also had an "announce" setting.
func TestLoadsSettingsWithAnnounce(t *testing.T) {
	f := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(f, []byte(`{"radio_serial":"1-2","ports":[{"name":"Morconi","port":4992,"announce":true},{"name":"B","port":4994,"announce":false}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadFrom(f).Get()
	if c.RadioSerial != "1-2" || len(c.Ports) != 2 || c.Ports[0] != (Port{"Morconi", 4992}) || c.Ports[1].Port != 4994 {
		t.Fatalf("%+v", c)
	}
}
