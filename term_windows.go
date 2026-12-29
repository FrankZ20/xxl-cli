//go:build windows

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

const (
	enableLineInput      = 0x0002
	enableEchoInput      = 0x0004
	enableProcessedInput = 0x0001
)

var (
	kernel32DLL        = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32DLL.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32DLL.NewProc("SetConsoleMode")
)

func readPasswordPrompt(prompt string) (string, error) {
	handle := os.Stdin.Fd()

	var oldMode uint32
	r1, _, getErr := procGetConsoleMode.Call(handle, uintptr(unsafe.Pointer(&oldMode)))
	if r1 == 0 {
		return "", fmt.Errorf("无法关闭控制台回显（%v），请改用 --password-stdin 或 --password-env", getErr)
	}

	newMode := (oldMode &^ enableEchoInput) | enableLineInput | enableProcessedInput
	r2, _, setErr := procSetConsoleMode.Call(handle, uintptr(newMode))
	if r2 == 0 {
		return "", fmt.Errorf("设置控制台无回显模式失败: %v", setErr)
	}

	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() {
			_, _, _ = procSetConsoleMode.Call(handle, uintptr(oldMode))
		})
	}
	defer func() {
		restore()
		fmt.Fprintln(os.Stderr)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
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
	return readLineWin(os.Stdin)
}

func readLineWin(r io.Reader) (string, error) {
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
