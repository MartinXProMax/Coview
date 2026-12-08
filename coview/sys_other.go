//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// Socket errors explainDial tells apart.
var errRefused, errNetUnreach, errHostUnreach error = syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.EHOSTUNREACH

// CoView only ships for Windows; these stubs let the room logic build and test elsewhere.
func hideConsole(*exec.Cmd)                                  {}
func listWindows() []Window                                  { return nil }
func windowExists(int64) bool                                { return true }
func windowMinimized(int64) bool                             { return false }
func viewerWindow(int) uintptr                               { return 0 }
func placeViewer(uintptr, uintptr, [4]float32, string, bool) {}
func closeWindow(uintptr)                                    {}
func allowThroughFirewall() bool                             { return true }
func killWithUs(int)                                         {}
func keyDown(int) bool                                       { return false }
