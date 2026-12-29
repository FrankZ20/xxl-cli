package main

import "errors"

const keyringServiceName = "xxl-cli"

var (
	errKeyringNotFound    = errors.New("凭据库中未找到对应密码")
	errKeyringUnavailable = errors.New("当前系统凭据库不可用")
)

func keyringAccountKey(profileName string) string {
	return "profile:" + profileName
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
