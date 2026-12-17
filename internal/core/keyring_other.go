//go:build !windows

package core

import "github.com/zalando/go-keyring"

// keyringGet은 OS 키체인(macOS Keychain, Secret Service)에서 읽는다.
// 키체인이 없거나 항목이 없으면 "".
func keyringGet(service, user string) string {
	v, err := keyring.Get(service, user)
	if err != nil {
		return ""
	}
	return v
}
