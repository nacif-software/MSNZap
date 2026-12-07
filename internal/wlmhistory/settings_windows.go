//go:build windows

package wlmhistory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const settingsBackup = "wlm-history-settings-original.json"

var historySettings = [...]string{"MessageLogVersion", "MessageLoggingEnabled", "MessageLogPath", "MessageLogShowHistory"}

type setting struct {
	Name  string
	Kind  string
	Value json.RawMessage
}

// BackupSettings snapshots only the four native history options for the bridge
// Passport. Call before changing the checkboxes in WLM. The original snapshot
// is never replaced. An empty account should sign in once before taking it.
func BackupSettings(dataDir string) error {
	exportMu.Lock()
	defer exportMu.Unlock()
	path := filepath.Join(dataDir, settingsBackup)
	if _, e := os.Lstat(path); e == nil {
		return nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	k, e := registry.OpenKey(registry.CURRENT_USER, profile, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if e != nil {
		return e
	}
	defer k.Close()
	saved := make([]setting, 0, len(historySettings))
	for _, name := range historySettings {
		s := setting{Name: name}
		_, t, err := k.GetValue(name, nil)
		var v any
		switch {
		case errors.Is(err, registry.ErrNotExist):
			s.Kind = "Absent"
		case err != nil:
			return err
		default:
			switch t {
			case registry.SZ:
				s.Kind = "String"
				v, _, err = k.GetStringValue(name)
			case registry.DWORD:
				s.Kind = "DWord"
				v, _, err = k.GetIntegerValue(name)
			case registry.BINARY:
				s.Kind = "Binary"
				var bits []byte
				bits, _, err = k.GetBinaryValue(name)
				v = bits
			default:
				return fmt.Errorf("unsupported saved preference type: %s", name)
			}
			if err != nil {
				return err
			}
		}
		s.Value, e = json.Marshal(v)
		if e != nil {
			return e
		}
		saved = append(saved, s)
	}
	b, e := json.Marshal(saved)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(dataDir, 0700); e != nil {
		return e
	}
	tmp, e := os.CreateTemp(dataDir, ".wlm-history-options-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(b)
	closeErr := tmp.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	e = os.Link(tmp.Name(), path)
	if errors.Is(e, os.ErrExist) {
		return nil
	}
	return e
}

// RestoreSettings is explicit undo of history options only. Never erase chat
// files or change any other Passport's preferences. A before-state captured
// by Windows PowerShell (UTF-8 BOM/UTF-16, numeric byte arrays) is accepted.
func RestoreSettings(dataDir string) error {
	exportMu.Lock()
	defer exportMu.Unlock()
	if e := messengerClosed(); e != nil {
		return e
	}
	path := filepath.Join(dataDir, settingsBackup)
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	b, _, e = unpack(b)
	if e != nil {
		return e
	}
	var items []setting
	if e = json.Unmarshal(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf}), &items); e != nil {
		return e
	}
	if len(items) != len(historySettings) {
		return errors.New("incomplete Messenger preference backup")
	}
	// Validate the entire snapshot before applying any of it. Captured names
	// cannot direct this function to unrelated values or registry locations.
	type value struct {
		kind  string
		str   string
		dword uint32
		bin   []byte
	}
	parsed := make(map[string]value, len(items))
	for _, s := range items {
		allowed := false
		for _, name := range historySettings {
			if s.Name == name {
				allowed = true
				break
			}
		}
		if _, dup := parsed[s.Name]; !allowed || dup {
			return errors.New("invalid Messenger preference name in backup")
		}
		v := value{kind: s.Kind}
		switch s.Kind {
		case "Absent":
			if string(s.Value) != "null" {
				return errors.New("invalid absent Messenger preference")
			}
		case "String":
			e = json.Unmarshal(s.Value, &v.str)
		case "Binary":
			e = json.Unmarshal(s.Value, &v.bin)
		case "DWord":
			e = json.Unmarshal(s.Value, &v.dword)
		default:
			return errors.New("unexpected Messenger preference kind")
		}
		if e != nil {
			return e
		}
		parsed[s.Name] = v
	}
	k, e := registry.OpenKey(registry.CURRENT_USER, profile, registry.SET_VALUE|registry.WOW64_32KEY)
	if e != nil {
		return e
	}
	defer k.Close()
	for _, name := range historySettings {
		v := parsed[name]
		switch v.kind {
		case "Absent":
			e = k.DeleteValue(name)
			if errors.Is(e, registry.ErrNotExist) {
				e = nil
			}
		case "String":
			e = k.SetStringValue(name, v.str)
		case "DWord":
			e = k.SetDWordValue(name, v.dword)
		case "Binary":
			e = k.SetBinaryValue(name, v.bin)
		}
		if e != nil {
			return e
		}
	}
	return os.Remove(path)
}
