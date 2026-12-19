//go:build darwin || linux

package main

func relaunchWithoutAsyncPreempt() bool { return false }
