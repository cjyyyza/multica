//go:build !windows

package util

import "os/exec"

// HideChildConsole is a no-op on non-Windows platforms.
func HideChildConsole(*exec.Cmd) {}

// EnsureHiddenConsole is a no-op on non-Windows platforms.
func EnsureHiddenConsole() {}
