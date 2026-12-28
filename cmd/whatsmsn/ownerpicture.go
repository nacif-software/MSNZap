//go:build windows || darwin || linux

package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"go.mau.fi/whatsmeow"
	"whatsmsn/internal/bridge"
)

func ownerPictureOnSignIn(h *bridge.Hub, email string) func(context.Context) {
	return func(ctx context.Context) {
		for {
			data, err := h.OwnPhoto(ctx)
			if errors.Is(err, whatsmeow.ErrNotLoggedIn) {
				// The user can sign in to WLM before scanning the WhatsApp QR.
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
					continue
				}
			}
			if err == nil && len(data) != 0 {
				err = importOwnerPicture(ctx, data, func(ctx context.Context, file string) error {
					return applyOwnerPicture(ctx, email, file)
				})
				if err == nil {
					log.Print("Messenger accepted the local account display picture.")
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Print("Could not select the account display picture. Use the private history page to select it manually.")
			}
			return
		}
	}
}

func importOwnerPicture(ctx context.Context, data []byte, apply func(context.Context, string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "msnzap-*.png")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return apply(ctx, file.Name())
}
