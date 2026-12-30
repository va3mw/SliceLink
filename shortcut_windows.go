package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// toolsShortcut and desktopShortcut are where the current user's shortcuts go,
// wherever Windows has those folders (a desktop can be in OneDrive).
func toolsShortcut() (string, error) {
	d, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	return filepath.Join(d, toolsGroup, "SliceLink.lnk"), err
}

func desktopShortcut() (string, error) {
	d, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	return filepath.Join(d, "SliceLink.lnk"), err
}

// writeShortcut creates or replaces the shortcut at path. It uses the
// WScript.Shell object through PowerShell; the values go in as environment
// variables, so no quoting is needed.
func writeShortcut(path, target string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	const script = `$ErrorActionPreference = 'Stop'
$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:SL_PATH)
$s.TargetPath = $env:SL_TARGET
$s.WorkingDirectory = $env:SL_DIR
$s.IconLocation = $env:SL_TARGET + ',0'
$s.Description = 'Use a Morconi with a remote FlexRadio'
$s.Save()`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(os.Environ(), "SL_PATH="+path, "SL_TARGET="+target, "SL_DIR="+filepath.Dir(target))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
