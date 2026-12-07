package wa

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestOwnPhotoRequiresLiveOwnerThroughoutFetch(t *testing.T) {
	c, h, _ := openTest(t)
	saveTestDevice(t, c)
	owner := c.wa.Store.GetJID()
	c.handle(t.Context(), &events.PairSuccess{ID: owner})
	if b, err := c.OwnPhoto(t.Context()); !errors.Is(err, whatsmeow.ErrNotLoggedIn) || b != nil {
		t.Fatalf("stored offline device supplied an owner picture: %v", err)
	}
	ready := true
	authenticated := func() bool { return ready }
	b, err := c.withPhotoOwner(t.Context(), authenticated, func(_ context.Context, j types.JID) ([]byte, error) {
		if j != owner.ToNonAD() {
			t.Fatalf("fetched %v, want authenticated owner %v", j, owner.ToNonAD())
		}
		return []byte("owner tile"), nil
	})
	if err != nil || string(b) != "owner tile" || len(h.Contacts()) != 0 {
		t.Fatalf("owner fetch failed or added self to roster: %v", err)
	}
	if _, err := c.target(owner.String()); err == nil || errors.Is(err, whatsmeow.ErrNotLoggedIn) {
		t.Fatal("self was not rejected as a messaging target independently of connection status")
	}
	for _, change := range []func(){
		func() { ready = false },
		func() { c.handle(t.Context(), &events.PairSuccess{ID: owner}) }, // same number, different grant
		func() { c.handle(t.Context(), &events.LoggedOut{}) },
	} {
		ready = true
		b, err := c.withPhotoOwner(t.Context(), authenticated, func(context.Context, types.JID) ([]byte, error) {
			change()
			return []byte("previous user's tile"), nil
		})
		if !errors.Is(err, whatsmeow.ErrNotLoggedIn) || b != nil {
			t.Fatal("stale owner tile escaped a session change")
		}
	}
}

func TestMessengerTileCentersPhotoWithoutLetterboxing(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 192, 48))
	// Only the center square is part of the portrait. The outer area is green.
	for y := range 48 {
		for x := range 192 {
			c := color.RGBA{G: 255, A: 255}
			if x >= 72 && x < 96 {
				c = color.RGBA{R: 255, A: 255}
			}
			if x >= 96 && x < 120 {
				c = color.RGBA{B: 255, A: 255}
			}
			src.SetRGBA(x, y, c)
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, src, nil); err != nil {
		t.Fatal(err)
	}
	data, err := readPhoto(&encoded)
	if err != nil {
		t.Fatal(err)
	}
	pic, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if pic.Bounds() != image.Rect(0, 0, 96, 96) {
		t.Fatal("incorrect tile geometry")
	}
	r, g, b, _ := pic.At(8, 48).RGBA()
	if r < 0xc000 || g > 0x4000 || b > 0x4000 {
		t.Fatal("left portrait region was not preserved")
	}
	r, g, b, _ = pic.At(88, 48).RGBA()
	if b < 0xc000 || g > 0x4000 || r > 0x4000 {
		t.Fatal("right portrait region was not preserved")
	}
}

func TestExactSizeWhatsAppPreviewBecomesCompactRGB8Tile(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 96, 96))
	for y := range 96 {
		for x := range 96 {
			src.SetRGBA(x, y, color.RGBA{uint8(x*x + y*7), uint8(x*19 + y*y), uint8(x*y + 11), 255})
		}
	}
	var input bytes.Buffer
	if err := jpeg.Encode(&input, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	check := func(input *bytes.Buffer) []byte {
		t.Helper()
		b, err := readPhoto(input)
		if err != nil {
			t.Fatal(err)
		}
		// Direct PNG encoding of a JPEG-decoded YCbCr preview selects 16-bit
		// RGB and can exceed 32 KiB even though it is already exactly 96x96.
		if len(b) >= 32<<10 || b[24] != 8 || b[25] != 2 {
			t.Fatalf("unexpected PNG: %d bytes, depth=%d color=%d", len(b), b[24], b[25])
		}
		return b
	}
	check(&input)
	src.SetRGBA(0, 0, color.RGBA{})
	if err := png.Encode(&input, src); err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(check(&input)))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := im.At(0, 0).RGBA()
	if r != 65535 || g != 65535 || b != 65535 || a != 65535 {
		t.Fatal("transparent pixel was not flattened on white")
	}
}
