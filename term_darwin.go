//go:build darwin

package main

import "syscall"

const (
	ioctlGetTermios = uintptr(syscall.TIOCGETA)
	ioctlSetTermios = uintptr(syscall.TIOCSETA)
)
