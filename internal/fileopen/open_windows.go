// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package fileopen

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const nameSurrogateBit = 0x20000000

var nameSurrogate = isNameSurrogate

type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

func open(name string, mode Mode) (*os.File, error) {
	if mode != Never {
		return os.Open(name)
	}
	h, err := openNoLinks(name)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

func check(name string, mode Mode) error {
	if mode != Never {
		return nil
	}
	h, err := openNoLinks(name)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}

func remove(name string, mode Mode) error {
	if mode != Never {
		return os.Remove(name)
	}
	handles, err := walkNoLinks(filepath.Dir(name), dirAccess, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, dirFlags)
	if err != nil {
		return err
	}
	defer closeHandles(handles)
	return os.Remove(name)
}

func hardlinkSuspect(string) bool {
	return false
}

func openNoLinks(name string) (windows.Handle, error) {
	handles, err := walkNoLinks(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return 0, err
	}
	last := len(handles) - 1
	closeHandles(handles[:last])
	return handles[last], nil
}

const dirAccess = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES

const dirFlags = windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_BACKUP_SEMANTICS

func walkNoLinks(name string, access, share, flags uint32) ([]windows.Handle, error) {
	pathErr := func(err error) error {
		return &os.PathError{Op: "open", Path: name, Err: err}
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, pathErr(err)
	}
	volume := walkVolume(abs)
	var parts []string
	for _, p := range strings.Split(abs[len(volume):], `\`) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return nil, pathErr(windows.ERROR_FILE_NOT_FOUND)
	}
	var handles []windows.Handle
	current := volume + `\`
	for i, part := range parts {
		current = filepath.Join(current, part)
		a, s, f := uint32(dirAccess), uint32(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE), uint32(dirFlags)
		if i == len(parts)-1 {
			a, s, f = access, share, flags
		}
		p, err := windows.UTF16PtrFromString(current)
		if err != nil {
			closeHandles(handles)
			return nil, pathErr(err)
		}
		h, err := windows.CreateFile(p, a, s, nil, windows.OPEN_EXISTING, f, 0)
		if err != nil {
			closeHandles(handles)
			return nil, pathErr(err)
		}
		link, err := nameSurrogate(h)
		if err != nil || link {
			_ = windows.CloseHandle(h)
			closeHandles(handles)
			if err != nil {
				return nil, pathErr(err)
			}
			return nil, refused(name, ReasonNever, -1, nil)
		}
		handles = append(handles, h)
	}
	return handles, nil
}

func walkVolume(abs string) string {
	volume := filepath.VolumeName(abs)
	if !strings.EqualFold(volume, `\\?\UNC`) {
		return volume
	}
	hostShare := strings.SplitN(abs[len(volume):], `\`, 4)
	if len(hostShare) < 3 {
		return abs
	}
	return volume + `\` + hostShare[1] + `\` + hostShare[2]
}

func closeHandles(handles []windows.Handle) {
	for _, h := range handles {
		_ = windows.CloseHandle(h)
	}
}

func isNameSurrogate(h windows.Handle) (bool, error) {
	var info fileAttributeTagInfo
	err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		return false, err
	}
	return info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && info.ReparseTag&nameSurrogateBit != 0, nil
}
