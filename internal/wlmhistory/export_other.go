//go:build !windows

package wlmhistory

import "whatsmsn/internal/bridge"

func Export(_ *bridge.Hub, _ string) (int, error) { return 0, ErrUnsupported }
func BackupSettings(_ string) error               { return ErrUnsupported }
func RestoreSettings(_ string) error              { return ErrUnsupported }
