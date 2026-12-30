package smartlink

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func crypt(in []byte, f func(in, out *windows.DataBlob) error) ([]byte, error) {
	if len(in) == 0 {
		return nil, errors.New("no data")
	}
	var out windows.DataBlob
	if err := f(&windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func protect(b []byte) ([]byte, error) {
	return crypt(b, func(in, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

func unprotect(b []byte) ([]byte, error) {
	return crypt(b, func(in, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}
