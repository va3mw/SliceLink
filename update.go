package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/va3mw/SliceLink/internal/logx"
)

// releasesAPI is the latest GitHub release. It only answers while the
// repository is public; a private repository returns 404.
const releasesAPI = "https://api.github.com/repos/va3mw/SliceLink/releases/latest"

var errNoRelease = errors.New("no public release of SliceLink yet")

type updateInfo struct {
	Version string
	SHA256  string
	URL     string // download URL of the exe
}

// fetchRelease reads the latest release: its tag (v0.5.3) is the version, and
// its exe asset (SliceLink-0.5.3.exe) carries the SHA-256 GitHub recorded.
func fetchRelease(apiURL string) (updateInfo, error) {
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return updateInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SliceLink/"+version)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return updateInfo{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return updateInfo{}, errNoRelease
	default:
		return updateInfo{}, fmt.Errorf("GitHub releases: %s", resp.Status)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return updateInfo{}, err
	}
	for _, a := range rel.Assets {
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if strings.HasPrefix(a.Name, "SliceLink") && strings.HasSuffix(a.Name, ".exe") && ok && len(sum) == 64 && a.URL != "" {
			return updateInfo{Version: strings.TrimPrefix(rel.TagName, "v"), SHA256: strings.ToLower(sum), URL: a.URL}, nil
		}
	}
	return updateInfo{}, errors.New("the latest release has no SliceLink exe with a checksum")
}

// newerVersion reports whether version a is newer than b ("0.10.0" > "0.9.2").
func newerVersion(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// swapExe puts newPath in place of exePath. A running exe cannot be
// overwritten on Windows but can be renamed, so the old one becomes
// <exe>.old and is deleted at the next start.
func swapExe(exePath, newPath string) error {
	old := exePath + ".old"
	os.Remove(old)
	if err := os.Rename(exePath, old); err != nil {
		return err
	}
	if err := os.Rename(newPath, exePath); err != nil {
		os.Rename(old, exePath) // put the original back
		return err
	}
	return nil
}

// waitForExit lets the previous copy close first: it holds the client ports.
func waitForExit(pid int, timeout time.Duration) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		p.Wait() // on Windows this waits for any process, not only children
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// CheckForUpdates looks for a newer release on GitHub and, if the operator
// agrees, downloads it, checks its SHA-256, swaps it in and restarts.
func (a *App) CheckForUpdates() (string, error) {
	info, err := fetchRelease(releasesAPI)
	if errors.Is(err, errNoRelease) {
		a.log.Log(logx.Info, "app", "update check: %v", err)
		return "There is " + err.Error(), nil
	}
	if err != nil {
		a.log.Log(logx.Warn, "app", "update check failed: %v", err)
		return "", fmt.Errorf("could not check for updates: %w", err)
	}
	if !newerVersion(info.Version, version) {
		a.log.Log(logx.Info, "app", "update check: %s is up to date", version)
		return "SliceLink " + version + " is up to date", nil
	}
	r, err := runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{Type: runtime.QuestionDialog, Title: "Update SliceLink",
		Message: fmt.Sprintf("SliceLink %s is available (you have %s).\n\nDownload and install it now? SliceLink restarts afterwards, which disconnects its clients.", info.Version, version)})
	if err != nil || r != "Yes" {
		return "", nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	a.log.Log(logx.Info, "app", "downloading SliceLink %s", info.Version)
	tmp, err := downloadUpdate(info, exe)
	if err == nil {
		if err = swapExe(exe, tmp); err != nil {
			os.Remove(tmp)
		}
	}
	if err != nil {
		a.log.Log(logx.Error, "app", "update failed: %v", err)
		return "", fmt.Errorf("update failed: %w", err)
	}
	a.log.Log(logx.Info, "app", "SliceLink %s installed; restarting", info.Version)
	cmd := exec.Command(exe, waitPIDFlag, strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("updated, but could not restart; please start SliceLink yourself: %w", err)
	}
	runtime.Quit(a.ctx)
	return "Updated to " + info.Version + "; restarting", nil
}

// startupChecks removes the exe left by the last update and notes a newer
// release in the log. It never installs anything.
func (a *App) startupChecks() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
	}
	info, err := fetchRelease(releasesAPI)
	switch {
	case err != nil:
		a.log.Log(logx.Debug, "app", "update check: %v", err)
	case newerVersion(info.Version, version):
		a.log.Log(logx.Info, "app", "SliceLink %s is available (you have %s): Settings > Check for updates", info.Version, version)
	}
}

// downloadUpdate saves the new exe as <exePath>.new and checks its SHA-256
// against the published one.
func downloadUpdate(info updateInfo, exePath string) (string, error) {
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Get(info.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: %s", resp.Status)
	}
	tmp := exePath + ".new"
	f, err := os.Create(tmp)
	if err != nil {
		return "", fmt.Errorf("cannot write next to the exe: %w", err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 100<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != info.SHA256 {
		err = errors.New("the download does not match the published checksum")
	}
	if err == nil && n < 1<<20 {
		err = errors.New("the download is too small to be SliceLink")
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}
