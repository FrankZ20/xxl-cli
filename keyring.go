package main

import (
	"errors"
	"fmt"
)

const keyringServiceName = "xxl-cli"

var (
	errKeyringNotFound    = errors.New("凭据库中未找到对应密码")
	errKeyringUnavailable = errors.New("当前系统凭据库不可用")
)

func keyringAccountKey(profileName string) string {
	return "profile:" + profileName
}

// validateKeyringKey 拒绝空值或包含换行/控制字符的键名，防止底层凭据命令注入或解析异常。
func validateKeyringKey(service, account string) error {
	if service == "" || account == "" {
		return fmt.Errorf("凭据库 service/account 不能为空")
	}
	for _, s := range []string{service, account} {
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] == 0x7f {
				return fmt.Errorf("凭据库标识包含非法控制字符")
			}
		}
	}
	return nil
}

func keyringSet(profileName, username, password string) error {
	return keyringSetWithService(keyringServiceName, keyringAccountKey(profileName), username, password)
}

func keyringGet(profileName string) (string, error) {
	return keyringGetWithService(keyringServiceName, keyringAccountKey(profileName))
}

func keyringDelete(profileName string) error {
	return keyringDeleteWithService(keyringServiceName, keyringAccountKey(profileName))
}
