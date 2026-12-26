//go:build !linux

package main

func kernelSyncStatus() string { return "unknown" }
