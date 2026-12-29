//go:build !windows && !darwin && !linux

package main

import (
	"context"

	"whatsmsn/internal/bridge"
)

// The native display-picture importer requires a local Windows Messenger client.
func ownerPictureOnSignIn(*bridge.Hub, string) func(context.Context) { return nil }
