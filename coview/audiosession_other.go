//go:build !windows

package main

// processVolume is a process's own volume in the system mixer; only Windows has one here.
type processVolume struct{ pid int }

func (p *processVolume) set(float32) {}
func (p *processVolume) close()      {}

// lockCOM is Windows': nothing to do here.
func lockCOM() (unlock func()) { return func() {} }
