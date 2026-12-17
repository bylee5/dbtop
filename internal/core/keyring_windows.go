package core

import (
	"encoding/binary"
	"unicode/utf16"

	"github.com/danieljoos/wincred"
)

// keyringGet은 Python keyring이 쓰는 자격 증명 관리자 항목을 그대로 읽는다:
// 대상 이름이 service(사용자 이름 일치) 또는 "user@service", 값은 UTF-16LE.
func keyringGet(service, user string) string {
	c, err := wincred.GetGenericCredential(service)
	if err != nil || c.UserName != user {
		if c, err = wincred.GetGenericCredential(user + "@" + service); err != nil {
			return ""
		}
	}
	b := c.CredentialBlob
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}
