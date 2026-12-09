//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// Socket errors explainDial tells apart.
var errRefused, errNetUnreach, errHostUnreach error = syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.EHOSTUNREACH

// CoView only ships for Windows; these stubs let the room logic build and test elsewhere.
func hideConsole(*exec.Cmd)                                      {}
func listWindows() []Window                                      { return nil }
func windowExists(int64) bool                                    { return true }
func windowMinimized(int64) bool                                 { return false }
func viewerWindow(int) uintptr                                   { return 0 }
func placeViewer(uintptr, uintptr, [4]float32, string, bool)     {}
func closeWindow(uintptr)                                        {}
func allowThroughFirewall() bool                                 { return true }
func killWithUs(int)                                             {}
func keyDown(int) bool                                           { return false }
func coverWindow(uintptr, uintptr)                               {}
func setOwner(uintptr, uintptr)                                  {}
func stackOver(uintptr, uintptr)                                 {}
func windowVisible(uintptr) bool                                 { return true }
func coverFrame(uintptr, uintptr)                                {}
func keepFromCapture(uintptr, bool)                              {}
func startHotkeys(func(int), func(int, bool)) func(hotkey, bool) { return nil }
func windowFrame(uintptr) (rect, bool)                           { return rect{}, false }
func windowBounds(uintptr) rect                                  { return rect{} }
func workArea(uintptr) rect                                      { return rect{} }
func windowScale(uintptr) float32                                { return 1 }
func cursorAt() [2]int32                                         { return [2]int32{} }
func placeAt(uintptr, rect)                                      {}
