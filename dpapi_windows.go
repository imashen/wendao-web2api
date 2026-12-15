//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

const cryptProtectUIForbidden = 0x1

type dataBlob struct {
	size uint32
	data *byte
}

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

func protectorName() string {
	return "dpapi"
}

func protectSecret(value []byte) ([]byte, error) {
	if len(value) == 0 {
		return nil, fmt.Errorf("cannot protect an empty secret")
	}
	inputBuffer := append([]byte(nil), value...)
	input := dataBlob{size: uint32(len(inputBuffer)), data: &inputBuffer[0]}
	description, err := syscall.UTF16PtrFromString("WenDao Web2API login")
	if err != nil {
		return nil, err
	}
	var output dataBlob
	result, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&input)),
		uintptr(unsafe.Pointer(description)),
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&output)),
	)
	if result == 0 {
		return nil, fmt.Errorf("DPAPI encryption failed: %w", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(output.data)))
	protected := append([]byte(nil), unsafe.Slice(output.data, int(output.size))...)
	return protected, nil
}

func unprotectSecret(value []byte) ([]byte, error) {
	if len(value) == 0 {
		return nil, fmt.Errorf("cannot decrypt an empty secret")
	}
	inputBuffer := append([]byte(nil), value...)
	input := dataBlob{size: uint32(len(inputBuffer)), data: &inputBuffer[0]}
	var output dataBlob
	result, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&output)),
	)
	if result == 0 {
		return nil, fmt.Errorf("DPAPI decryption failed: %w", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(output.data)))
	plain := append([]byte(nil), unsafe.Slice(output.data, int(output.size))...)
	return plain, nil
}
