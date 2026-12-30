package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestAdoptOldData(t *testing.T) {
	base := t.TempDir()
	old, dir := filepath.Join(base, "proxcustode"), filepath.Join(base, "proxstash")
	write := func(name, text string) {
		os.MkdirAll(old, 0o700)
		if err := os.WriteFile(filepath.Join(old, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := adoptOldData(old, dir); err != nil {
		t.Fatal("nothing to adopt:", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	write("config.vault", "v")
	write("cronologia.json", "h")
	write("istanza.json", `{"addr":"`+ln.Addr().String()+`"}`)
	if adoptOldData(old, dir) == nil {
		t.Fatal("data taken from a running program")
	}
	ln.Close()
	if err := adoptOldData(old, dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"config.vault", "history.json"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Error(err)
		}
	}
	// Newer data is never overwritten.
	write("config.vault", "stale")
	if err := adoptOldData(old, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.vault")); string(b) != "v" {
		t.Error("current data replaced")
	}
}
