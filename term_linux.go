//go:build linux

package main

import "syscall"

const (
	ioctlGetTermios = uintptr(syscall.TCGETS)
	ioctlSetTermios = uintptr(syscall.TCSETS)
)
