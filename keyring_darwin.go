//go:build darwin

package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
)

const (
	macSecurityBin = "/usr/bin/security"
	macB64Prefix   = "b64:"
)

// keyringSetWithService 使用 security -i 从 stdin 传入命令，避免密码出现在进程参数列表中。
// 存储值统一编码为纯 ASCII 的 "b64:<base64>"，彻底消除引号、反斜杠及非 ASCII 字节的解析差异。
func keyringSetWithService(service, account, _ string, password string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	if _, err := exec.LookPath(macSecurityBin); err != nil {
		return errKeyringUnavailable
	}
	encoded := macB64Prefix + base64.StdEncoding.EncodeToString([]byte(password))
	cmdLine := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n",
		quoteSecurityArg(service), quoteSecurityArg(account), quoteSecurityArg(encoded))

	cmd := exec.Command(macSecurityBin, "-i")
	cmd.Stdin = strings.NewReader(cmdLine)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	errText := strings.TrimSpace(stderr.String())
	// security -i 在部分错误场景下可能返回退出码 0 但向 stderr 输出错误，因此两者均须检查。
	if err != nil || errText != "" {
		if err != nil {
			return fmt.Errorf("写入 macOS 钥匙串失败: %s (%w)", errText, err)
		}
		return fmt.Errorf("写入 macOS 钥匙串失败: %s", errText)
	}
	return nil
}

func keyringGetWithService(service, account string) (string, error) {
	if err := validateKeyringKey(service, account); err != nil {
		return "", err
	}
	if _, err := exec.LookPath(macSecurityBin); err != nil {
		return "", errKeyringUnavailable
	}
	cmd := exec.Command(macSecurityBin, "find-generic-password", "-s", service, "-a", account, "-w")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 44 {
			return "", errKeyringNotFound
		}
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "could not be found") {
			return "", errKeyringNotFound
		}
		return "", fmt.Errorf("读取 macOS 钥匙串失败: %s (%w)", msg, err)
	}
	raw := strings.TrimRight(stdout.String(), "\r\n")
	if strings.HasPrefix(raw, macB64Prefix) {
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, macB64Prefix))
		if err == nil {
			return string(b), nil
		}
	}
	return raw, nil
}

func keyringDeleteWithService(service, account string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	if _, err := exec.LookPath(macSecurityBin); err != nil {
		return errKeyringUnavailable
	}
	cmd := exec.Command(macSecurityBin, "delete-generic-password", "-s", service, "-a", account)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 44 {
			return nil
		}
		if strings.Contains(stderr.String(), "could not be found") {
			return nil
		}
		return fmt.Errorf("删除 macOS 钥匙串条目失败: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func quoteSecurityArg(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}
