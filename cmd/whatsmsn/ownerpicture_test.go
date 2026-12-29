//go:build windows || darwin || linux

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
)

func TestOwnerPictureTemporaryFileEndsWithImport(t *testing.T) {
	picture := []byte("synthetic picture bytes")
	for _, failure := range []error{nil, errors.New("import declined")} {
		var selected string
		err := importOwnerPicture(t.Context(), picture, func(_ context.Context, file string) error {
			selected = file
			data, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(data, picture) {
				t.Fatal("the importer could not read the complete picture")
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatalf("unexpected import result: %v", err)
		}
		if _, err := os.Stat(selected); !errors.Is(err, os.ErrNotExist) || selected == "" {
			t.Fatal("temporary picture was not removed after import")
		}
	}
}
