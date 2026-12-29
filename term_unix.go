//go:build darwin || linux

package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

func readPasswordPrompt(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())

	var oldState syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlGetTermios, uintptr(unsafe.Pointer(&oldState))); errno != 0 {
		return "", fmt.Errorf("无法关闭终端回显（%v），请改用 --password-stdin 或 --password-env", errno)
	}

	newState := oldState
	newState.Lflag &^= syscall.ECHO
	newState.Lflag |= syscall.ICANON | syscall.ISIG
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlSetTermios, uintptr(unsafe.Pointer(&newState))); errno != 0 {
		return "", fmt.Errorf("设置终端无回显模式失败: %v", errno)
	}

	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() {
			_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlSetTermios, uintptr(unsafe.Pointer(&oldState)))
		})
	}
	defer func() {
		restore()
		fmt.Fprintln(os.Stderr)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sigCh)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-sigCh:
			restore()
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()

	fmt.Fprint(os.Stderr, prompt)
	return readLineRawFD(os.Stdin)
}

func readLineRawFD(r io.Reader) (string, error) {
	var buf []byte
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				break
			}
			if b[0] != '\r' {
				buf = append(buf, b[0])
			}
		}
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				break
			}
			return "", err
		}
	}
	return strings.TrimRight(string(buf), "\r\n"), nil
}
