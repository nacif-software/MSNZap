//go:build windows

package wlmhistory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"whatsmsn/internal/bridge"
)

const profile = `Software\Microsoft\MSNMessenger\PerPassportSettings\3650592240`

var exportMu sync.Mutex

func messengerClosed() error {
	snap, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for e = windows.Process32First(snap, &p); e == nil; e = windows.Process32Next(snap, &p) {
		if strings.EqualFold(windows.UTF16ToString(p.ExeFile[:]), "msnmsgr.exe") {
			return ErrRunning
		}
	}
	if errors.Is(e, windows.ERROR_NO_MORE_FILES) {
		return nil
	}
	return e
}

func historyPath() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, profile, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return "", ErrDisabled
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	// WLM validates this opaque value against the signed-in account; its mere
	// presence does NOT authorize an export. Require an explicit import action,
	// and reject definitely-disabled profiles without decoding or forging it.
	n, kind, err := k.GetValue("MessageLoggingEnabled", nil)
	if errors.Is(err, registry.ErrNotExist) {
		return "", ErrDisabled
	}
	if err != nil {
		return "", err
	}
	if kind != registry.BINARY || n == 0 {
		return "", ErrDisabled
	}
	show, _, err := k.GetIntegerValue("MessageLogShowHistory")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return "", err
	}
	if err == nil && show == 0 {
		return "", ErrDisabled
	}
	dir, _, err := k.GetStringValue("MessageLogPath")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return "", err
	}
	if dir == "" {
		docs, e := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
		if e != nil {
			return "", e
		}
		dir = filepath.Join(docs, "My Received Files", "me3650592240", "History")
	}
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || len(filepath.VolumeName(dir)) != 2 {
		return "", errors.New("choose a local absolute history folder in Messenger")
	}
	drive, err := windows.UTF16PtrFromString(filepath.VolumeName(dir) + `\`)
	if err != nil {
		return "", err
	}
	if windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return "", errors.New("choose a local fixed-drive history folder in Messenger")
	}
	return dir, nil
}

func plainPath(p string) error { // Never follow a reparse point into another account, cloud mount or network share.
	for path := p; ; path = filepath.Dir(path) {
		s, e := windows.UTF16PtrFromString(path)
		if e != nil {
			return e
		}
		a, e := windows.GetFileAttributes(s)
		if e != nil && !errors.Is(e, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(e, windows.ERROR_PATH_NOT_FOUND) {
			return e
		}
		if e == nil && a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("linked or cloud-managed history paths are not supported; select a private local folder")
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	return nil
}

// Export is an explicit user action that writes private, plaintext native logs.
// It imports one contact (or all contacts if contactID is empty) while WLM is
// closed, returning the number actually committed, including on partial error.
func Export(h *bridge.Hub, contactID string) (int, error) {
	exportMu.Lock()
	defer exportMu.Unlock()
	dir, err := historyPath()
	if err != nil {
		return 0, err
	}
	if err = messengerClosed(); err != nil {
		return 0, err
	}
	if err = plainPath(dir); err != nil {
		return 0, err
	}
	n := 0
	found := false
	for _, c := range h.Contacts() {
		if contactID != "" && contactID != c.ID {
			continue
		}
		found = true
		entries, e := contactHistory(h, c.ID)
		if e != nil {
			return n, e
		}
		if len(entries) == 0 {
			continue
		}
		name, e := filename(c.Email)
		if e != nil {
			return n, e
		}
		if e = os.MkdirAll(dir, 0700); e != nil {
			return n, e
		}
		added, e := updateLog(filepath.Join(dir, name), c, entries, messengerClosed)
		n += added
		if e != nil {
			return n, e
		}
	}
	if contactID != "" && !found {
		return n, errors.New("contact is no longer on this roster")
	}
	return n, nil
}

func contactHistory(h *bridge.Hub, id string) ([]bridge.HistoryEntry, error) {
	const size = 200
	entries, err := h.History(id, 0, size)
	if err != nil {
		return nil, err
	}
	for count := len(entries); count == size; {
		page, e := h.History(id, entries[len(entries)-1].Cursor, size)
		if e != nil {
			return nil, e
		}
		entries = append(entries, page...)
		count = len(page)
	}
	return entries, nil
}

var replaceFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

func updateLog(path string, c bridge.Contact, entries []bridge.HistoryEntry, ensureClosed func() error) (int, error) {
	if err := ensureClosed(); err != nil {
		return 0, err
	}
	if err := plainPath(path); err != nil {
		return 0, err
	}
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// Deny concurrent write opens, including any chat writer starting after the
	// initial process check. DELETE sharing permits an atomic ReplaceFile on NTFS.
	handle, err := windows.CreateFile(dst, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	existing := err == nil
	var raw []byte
	if existing {
		f := os.NewFile(uintptr(handle), path)
		defer f.Close()
		stat, e := f.Stat()
		if e != nil {
			return 0, e
		}
		if !stat.Mode().IsRegular() || stat.Size() == 0 {
			return 0, errors.New("refusing to replace an empty or non-regular native history file")
		}
		raw, e = io.ReadAll(f)
		if e != nil {
			return 0, e
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, err
	}
	data, n, err := merge(raw, c, entries)
	if err != nil || n == 0 {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".whatsmsn-history-*.tmp")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if err = ensureClosed(); err != nil {
		return 0, err
	}
	src, err := windows.UTF16PtrFromString(tmp.Name())
	if err != nil {
		return 0, err
	}
	if !existing {
		if err = windows.MoveFile(src, dst); err != nil {
			return 0, err
		}
		return n, nil
	}
	// Preserve the very first existing native log, byte-for-byte and without
	// ever replacing a previous backup. ReplaceFile also preserves the file ACL.
	backup := path + ".whatsmsn-original"
	if err = plainPath(backup); err != nil {
		return 0, err
	}
	if _, e := os.Lstat(backup); errors.Is(e, os.ErrNotExist) {
		if err = os.Link(path, backup); err != nil {
			return 0, fmt.Errorf("preserve original native history: %w", err)
		}
	} else if e != nil {
		return 0, e
	}
	ok, _, e := replaceFile.Call(uintptr(unsafe.Pointer(dst)), uintptr(unsafe.Pointer(src)), 0, 0, 0, 0)
	if ok == 0 {
		return 0, fmt.Errorf("replace native history: %w", e)
	}
	return n, nil
}
