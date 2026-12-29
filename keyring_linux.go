//go:build !darwin && !windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func keyringSetWithService(service, account, _ string, password string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	bin, err := secretToolPath()
	if err != nil {
		return err
	}
	label := fmt.Sprintf("%s (%s)", service, account)
	cmd := exec.Command(bin, "store", "--label="+label, "service", service, "account", account)
	cmd.Stdin = strings.NewReader(password)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("写入 secret-tool 失败: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func keyringGetWithService(service, account string) (string, error) {
	if err := validateKeyringKey(service, account); err != nil {
		return "", err
	}
	bin, err := secretToolPath()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(bin, "lookup", "service", service, "account", account)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 && stderr.Len() == 0 {
			return "", errKeyringNotFound
		}
		return "", fmt.Errorf("读取 secret-tool 失败: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	pw := strings.TrimRight(stdout.String(), "\r\n")
	if pw == "" {
		return "", errKeyringNotFound
	}
	return pw, nil
}

func keyringDeleteWithService(service, account string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	bin, err := secretToolPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "clear", "service", service, "account", account)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 && stderr.Len() == 0 {
			return nil
		}
		return fmt.Errorf("删除 secret-tool 凭据失败: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func secretToolPath() (string, error) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return "", errKeyringUnavailable
	}
	bin, err := exec.LookPath("secret-tool")
	if err != nil {
		return "", errKeyringUnavailable
	}
	return bin, nil
}
