package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/logx"
)

// toolsGroup is the Start menu folder shared by VA3MW's programs.
const toolsGroup = "VA3MW Tools"

// installedExe is where Install puts SliceLink. Settings and logs stay in the
// user's own folder.
func installedExe() string {
	dir := `C:\Program Files`
	for _, v := range []string{"ProgramW6432", "ProgramFiles"} {
		if d := os.Getenv(v); d != "" {
			dir = d
			break
		}
	}
	return filepath.Join(dir, "SliceLink", "SliceLink.exe")
}

func samePath(a, b string) bool {
	ca, errA := filepath.Abs(a)
	cb, errB := filepath.Abs(b)
	return errA == nil && errB == nil && strings.EqualFold(ca, cb)
}

// Installed reports whether this copy runs from the install folder.
func (a *App) Installed() bool {
	exe, _ := os.Executable()
	return samePath(exe, installedExe())
}

// ask shows a Yes/No question and reports whether the answer was Yes.
func (a *App) ask(title, msg string) bool {
	r, err := runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{Type: runtime.QuestionDialog, Title: title, Message: msg})
	return err == nil && r == "Yes"
}

// Install copies the running exe to Program Files, adds the shortcuts and
// restarts from there. It returns "" if the user cancels.
func (a *App) Install() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dst := installedExe()
	if samePath(exe, dst) {
		return "SliceLink is already installed", nil
	}
	if !a.ask("Install SliceLink", "Install SliceLink in "+filepath.Dir(dst)+" and add it to "+toolsGroup+" in the Start menu?\n\n"+
		"Windows asks for administrator permission. Your sign-in and settings are kept. SliceLink then restarts, which disconnects its clients. "+
		"If Windows Firewall asks again, allow private networks only.") {
		return "", nil
	}
	desktop := a.ask("Install SliceLink", "Add a desktop shortcut too?")
	if err := placeExe(exe, dst); err != nil {
		a.log.Log(logx.Error, "app", "install failed: %v", err)
		return "", fmt.Errorf("install failed: %w", err)
	}
	a.log.Log(logx.Info, "app", "installed to %s", dst)
	_ = a.addShortcut(toolsShortcut, dst) // a failure is logged; the install itself worked
	if p, err := desktopShortcut(); err == nil {
		_, statErr := os.Stat(p)
		if desktop || statErr == nil { // an existing one must not start the old copy
			_ = a.addShortcut(desktopShortcut, dst)
		}
	}
	return "Installed; restarting", a.restartAs(dst)
}

// AddToTools puts the running copy in the VA3MW Tools group of the Start menu.
func (a *App) AddToTools() (string, error) {
	return "Added to " + toolsGroup + " in the Start menu", a.shortcutToSelf(toolsShortcut)
}

// AddToDesktop puts a shortcut to the running copy on the desktop.
func (a *App) AddToDesktop() (string, error) {
	return "Desktop shortcut created", a.shortcutToSelf(desktopShortcut)
}

func (a *App) shortcutToSelf(where func() (string, error)) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return a.addShortcut(where, exe)
}

func (a *App) addShortcut(where func() (string, error), target string) error {
	p, err := where()
	if err == nil {
		err = writeShortcut(p, target)
	}
	if err != nil {
		a.log.Log(logx.Warn, "app", "shortcut failed: %v", err)
		return fmt.Errorf("could not create the shortcut: %w", err)
	}
	a.log.Log(logx.Info, "app", "shortcut created: %s", p)
	return nil
}

// restartAs starts exe and closes this copy. The new one waits for this one to
// exit, since it holds the client ports.
func (a *App) restartAs(exe string) error {
	cmd := exec.Command(exe, waitPIDFlag, strconv.Itoa(os.Getpid()))
	cmd.Dir = config.Dir()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("could not restart; please start %s yourself: %w", exe, err)
	}
	runtime.Quit(a.ctx)
	return nil
}

// placeExe puts src at dst. If the folder needs administrator rights, it does
// so in an elevated copy, which shows the Windows permission prompt.
func placeExe(src, dst string) error {
	err := installTo(src, dst)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return installElevated(src, dst)
}

// installTo copies src to dst. An exe already there is moved aside to .old
// first, since it may be running.
func installTo(src, dst string) error {
	if samePath(src, dst) {
		return errors.New("SliceLink is already running from " + filepath.Dir(dst))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	err := copyFile(src, tmp)
	if err == nil {
		if _, statErr := os.Stat(dst); statErr != nil {
			err = os.Rename(tmp, dst)
		} else {
			err = swapExe(dst, tmp)
		}
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
