//go:build !windows

package main

import "errors"

// Only Windows records one program's sound here.

func canRecordApps() bool   { return false }
func audioApps() []AudioApp { return nil }

func startAppRecording(int, func([]float32)) (func(), <-chan struct{}, error) {
	return nil, nil, errors.New("这里不能只录一个程序的声音")
}

func processRunning(int) bool { return false }

func windowTitleOf(int, string) string { return "" }
