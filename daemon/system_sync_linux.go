package main

import "syscall"

func kernelSyncStatus() string {
	// Modes must remain zero. Read kernel clock discipline without changing it.
	var clock syscall.Timex
	state, err := syscall.Adjtimex(&clock)
	return clockEvidence(state, int(clock.Status), err)
}
