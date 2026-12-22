//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// Non-Windows builds exist only so the unit tests can run.
func regString(string) string             { return "" }
func regKeyExists() bool                  { return false }
func runningPlex() (bool, string)         { return false, "" }
func listDrives() []Drive                 { return nil }
func changeLetter(cur, want string) error { return errors.New("Windows only") }
func volumeName(string) string            { return "" }
func plexVersion(string) string           { return "" }
func freeSpace(string) (uint64, bool)     { return 0, false }
func alertBox(title, text string)         {}
func hideChild(*exec.Cmd)                 {}
func detachConsole()                      {}
func openWindow(url string) error         { return errors.New("Windows only") }
func plexForeign() bool                   { return false }
func keepAwake() func()                   { return func() {} }
func startAsUser(exe string) bool         { return false }

func processStart(pid int) (time.Time, bool) {
	return time.Time{}, syscall.Kill(pid, 0) == nil
}
