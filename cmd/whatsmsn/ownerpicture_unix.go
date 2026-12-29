//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// Messenger runs under Wine. The launcher names the program that hands
// the picture to Messenger's automation object (wine/tools/setpicture.c).
func applyOwnerPicture(ctx context.Context, email, file string) error {
	helper := os.Getenv("MSNZAP_PICTURE_HELPER")
	if helper == "" {
		return errors.New("no display picture helper")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper)
	cmd.Env = append(cmd.Environ(), "MSNZAP_TILE_ACCOUNT="+email, "MSNZAP_TILE_FILE="+file)
	return cmd.Run()
}
