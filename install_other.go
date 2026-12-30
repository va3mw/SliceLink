//go:build !windows

package main

import "errors"

var errWindowsOnly = errors.New("only supported on Windows")

const (
	elevatedInstallFlag = "-elevated-install"
	firewallFlag        = "-elevated-firewall"
)

var errElevationCancelled = errors.New("permission was not given")

func toolsShortcut() (string, error)       { return "", errWindowsOnly }
func desktopShortcut() (string, error)     { return "", errWindowsOnly }
func writeShortcut(string, string) error   { return errWindowsOnly }
func installElevated(string, string) error { return errWindowsOnly }
func runElevatedInstall([]string) int      { return 2 }
func allowElevated() error                 { return errWindowsOnly }
func runElevatedFirewall([]string) int     { return 2 }
