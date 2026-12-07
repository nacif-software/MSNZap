//go:build windows

package wlmhistory

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"whatsmsn/internal/bridge"
)

func TestWindowsImportPreservesOriginalAndHonorsConcurrentStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.xml")
	const original = `<?xml version="1.0"?><Log FirstSessionID="1" LastSessionID="1"><!--original--></Log>`
	if e := os.WriteFile(path, []byte(original), 0600); e != nil {
		t.Fatal(e)
	}
	c := bridge.Contact{Name: "Peer"}
	rows := []bridge.HistoryEntry{{MessageID: "test", Timestamp: time.Unix(1700000000, 0), Text: "fixture text"}}
	checked := false
	_, e := updateLog(path, c, rows, func() error {
		if checked {
			return ErrRunning
		}
		checked = true
		return nil
	})
	if !errors.Is(e, ErrRunning) {
		t.Fatal(e)
	}
	got, e := os.ReadFile(path)
	if e != nil || string(got) != original {
		t.Fatal("changed history after concurrent launch")
	}
	closed := func() error { return nil }
	if n, e := updateLog(path, c, rows, closed); e != nil || n != 1 {
		t.Fatalf("first import: %d %v", n, e)
	}
	rows = append(rows, bridge.HistoryEntry{MessageID: "second", Timestamp: time.Unix(1700000002, 0), Text: "second"})
	if n, e := updateLog(path, c, rows, closed); e != nil || n != 1 {
		t.Fatalf("second import: %d %v", n, e)
	}
	got, e = os.ReadFile(path + ".whatsmsn-original")
	if e != nil || string(got) != original {
		t.Fatal("overwrote original backup")
	}
}

func TestImportIncludesOlderPagesFromBridge(t *testing.T) {
	h, err := bridge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	const peer = "1@s.whatsapp.net"
	ts := time.Unix(1700000000, 0)
	var records []bridge.HistoryEntry
	for i := range 205 {
		records = append(records, bridge.HistoryEntry{MessageID: strconv.Itoa(i), Text: "row " + strconv.Itoa(i), Timestamp: ts})
	}
	h.Import(peer, "Fixture", records)
	page, err := contactHistory(h, peer)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != len(records) || page[0].MessageID != "204" || page[204].MessageID != "0" {
		t.Fatal("lost older messages or tie ordering at page boundary")
	}
	path := filepath.Join(t.TempDir(), "fixture.xml")
	n, err := updateLog(path, bridge.Contact{Name: "Fixture"}, page, func() error { return nil })
	if err != nil || n != 205 {
		t.Fatalf("native export: %d %v", n, err)
	}
	if n, err = updateLog(path, bridge.Contact{Name: "Fixture"}, page, func() error { return nil }); err != nil || n != 0 {
		t.Fatalf("duplicate reimport across cursor boundary: %d %v", n, err)
	}
}
