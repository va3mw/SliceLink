package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdate(t *testing.T) {
	exe := bytes.Repeat([]byte("new"), 1<<20)
	served := exe
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v0.10.0","assets":[{"name":"SliceLink-0.10.0.exe","digest":"sha256:%x","browser_download_url":"%s/exe"}]}`, sha256.Sum256(exe), srv.URL)
	})
	mux.HandleFunc("/exe", func(w http.ResponseWriter, _ *http.Request) { w.Write(served) })

	if _, err := fetchRelease(srv.URL + "/none"); !errors.Is(err, errNoRelease) {
		t.Fatalf("private repository: %v", err)
	}
	info, err := fetchRelease(srv.URL + "/latest")
	if err != nil || !newerVersion(info.Version, "0.9.9") || newerVersion("0.3.0", "0.3.0") {
		t.Fatalf("%+v %v", info, err)
	}

	cur := filepath.Join(t.TempDir(), "SliceLink.exe")
	if err := os.WriteFile(cur, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	served = append([]byte("tampered"), exe...)
	if _, err := downloadUpdate(info, cur); err == nil {
		t.Fatal("a download with the wrong checksum was accepted")
	}
	if _, err := os.Stat(cur + ".new"); err == nil {
		t.Fatal("the bad download was left behind")
	}
	served = exe
	tmp, err := downloadUpdate(info, cur)
	if err != nil {
		t.Fatal(err)
	}
	if err := swapExe(cur, tmp); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cur); !bytes.Equal(b, exe) {
		t.Fatal("the new exe is not in place")
	}
}
