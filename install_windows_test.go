package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallTo(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "SliceLink-9.exe"), filepath.Join(dir, "Program Files", "SliceLink", "SliceLink.exe")
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	for i, body := range []string{"one", "two"} { // a first install, then over the top
		_ = os.WriteFile(src, []byte(body), 0o644)
		if err := installTo(src, dst); err != nil {
			t.Fatal(err)
		}
		if read(dst) != body || i == 1 && read(dst+".old") != "one" {
			t.Fatalf("installed %q, old %q", read(dst), read(dst+".old"))
		}
	}
	if err := installTo(dst, dst); err == nil {
		t.Fatal("installed onto itself")
	}
	if err := installTo(filepath.Join(dir, "missing.exe"), dst); err == nil || read(dst) != "two" {
		t.Fatalf("a failed install changed the program: %v", err)
	}
}

// The elevated copy reports its result through a file and its exit code.
func TestElevatedSide(t *testing.T) {
	dir := t.TempDir()
	src, res := filepath.Join(dir, "a.exe"), filepath.Join(dir, "result.txt")
	_ = os.WriteFile(src, []byte("x"), 0o644)
	if c := runElevatedInstall([]string{src, filepath.Join(dir, "in", "b.exe"), res}); c != 0 {
		t.Fatal(c)
	}
	if c := runElevatedInstall([]string{src, src, res}); c != 1 {
		t.Fatal(c)
	}
	if b, _ := os.ReadFile(res); !strings.Contains(string(b), "already running") {
		t.Fatalf("result %q", b)
	}
}

func TestShortcut(t *testing.T) {
	for _, f := range []func() (string, error){toolsShortcut, desktopShortcut} {
		if p, err := f(); err != nil || !filepath.IsAbs(p) {
			t.Fatal(p, err)
		}
	}
	if p, _ := toolsShortcut(); !strings.HasSuffix(p, `\Programs\VA3MW Tools\SliceLink.lnk`) {
		t.Fatal(p)
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "VA3MW Tools", "SliceLink.lnk")
	for _, name := range []string{"it's old.exe", "new $x.exe"} { // the second replaces the first
		target := filepath.Join(dir, name)
		_ = os.WriteFile(target, nil, 0o644)
		if err := writeShortcut(link, target); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("powershell.exe", "-NoProfile", "-Command", "(New-Object -ComObject WScript.Shell).CreateShortcut($env:SL_PATH).TargetPath")
		cmd.Env = append(os.Environ(), "SL_PATH="+link)
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || filepath.Base(got) != name {
			t.Fatalf("starts %q, want %q (%v)", got, name, err)
		}
	}
}
