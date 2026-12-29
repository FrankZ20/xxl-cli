//go:build windows

package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	errorNotFound           = syscall.Errno(1168) // ERROR_NOT_FOUND
)

type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

var (
	advapi32DLL    = syscall.NewLazyDLL("advapi32.dll")
	procCredWriteW = advapi32DLL.NewProc("CredWriteW")
	procCredReadW  = advapi32DLL.NewProc("CredReadW")
	procCredDelete = advapi32DLL.NewProc("CredDeleteW")
	procCredFree   = advapi32DLL.NewProc("CredFree")
)

func winTargetName(service, account string) string {
	return service + ":" + account
}

func keyringSetWithService(service, account, username, password string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	targetPtr, err := syscall.UTF16PtrFromString(winTargetName(service, account))
	if err != nil {
		return err
	}
	if username == "" {
		username = account
	}
	userPtr, err := syscall.UTF16PtrFromString(username)
	if err != nil {
		return err
	}
	pwBytes := []byte(password)
	var blobPtr *byte
	if len(pwBytes) > 0 {
		blobPtr = &pwBytes[0]
	}
	cred := winCredential{
		Type:               credTypeGeneric,
		TargetName:         targetPtr,
		CredentialBlobSize: uint32(len(pwBytes)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocalMachine,
		UserName:           userPtr,
	}
	r1, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(targetPtr)
	runtime.KeepAlive(userPtr)
	runtime.KeepAlive(pwBytes)
	runtime.KeepAlive(&cred)
	if r1 == 0 {
		return fmt.Errorf("写入 Windows 凭据管理器失败: %w", callErr)
	}
	return nil
}

func keyringGetWithService(service, account string) (string, error) {
	if err := validateKeyringKey(service, account); err != nil {
		return "", err
	}
	targetPtr, err := syscall.UTF16PtrFromString(winTargetName(service, account))
	if err != nil {
		return "", err
	}
	var cred *winCredential
	r1, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(credTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	runtime.KeepAlive(targetPtr)
	if r1 == 0 {
		if callErr == errorNotFound {
			return "", errKeyringNotFound
		}
		return "", fmt.Errorf("读取 Windows 凭据管理器失败: %w", callErr)
	}
	if cred == nil {
		return "", errKeyringNotFound
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))

	if cred.CredentialBlobSize == 0 || cred.CredentialBlob == nil {
		return "", nil
	}
	b := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	return string(b), nil
}

func keyringDeleteWithService(service, account string) error {
	if err := validateKeyringKey(service, account); err != nil {
		return err
	}
	targetPtr, err := syscall.UTF16PtrFromString(winTargetName(service, account))
	if err != nil {
		return err
	}
	r1, _, callErr := procCredDelete.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(credTypeGeneric),
		0,
	)
	runtime.KeepAlive(targetPtr)
	if r1 == 0 && callErr != errorNotFound {
		return fmt.Errorf("删除 Windows 凭据管理器条目失败: %w", callErr)
	}
	return nil
}
