//go:build windows

package securestore

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// entropy ties the blob to this application: the same Windows user could not
// decrypt it with another program's DPAPI call.
var entropy = []byte("github.com/vj1024/ssh-tunnel config v1")

var (
	crypt32                = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	size uint32
	data *byte
}

func blob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{size: uint32(len(b)), data: &b[0]}
}

func (b dataBlob) bytes() []byte {
	if b.size == 0 || b.data == nil {
		return nil
	}
	out := make([]byte, b.size)
	copy(out, unsafe.Slice(b.data, b.size))
	return out
}

// protect seals blob for the current user with DPAPI.
func protect(in []byte) ([]byte, error) {
	var (
		inBlob, entropyBlob, outBlob dataBlob
	)
	inBlob, entropyBlob = blob(in), blob(entropy)
	// CRYPTPROTECT_UI_FORBIDDEN: never prompt, this runs unattended in a tray app.
	const cryptprotectUIForbidden = 0x1
	ok, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		uintptr(unsafe.Pointer(&entropyBlob)),
		0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if ok == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.data)))
	return outBlob.bytes(), nil
}

// unprotect opens a blob sealed by protect.
func unprotect(in []byte) ([]byte, error) {
	if len(in) == 0 {
		return nil, nil
	}
	inBlob, entropyBlob := blob(in), blob(entropy)
	var outBlob dataBlob
	// CRYPTPROTECT_UI_FORBIDDEN, as above.
	const cryptprotectUIForbidden = 0x1
	ok, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		uintptr(unsafe.Pointer(&entropyBlob)),
		0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if ok == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w（配置可能是由其他 Windows 用户加密的）", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.data)))
	return outBlob.bytes(), nil
}
