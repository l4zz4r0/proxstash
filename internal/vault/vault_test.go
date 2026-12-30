package vault

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"proxstash/internal/model"
)

func TestVault(t *testing.T) {
	dir := t.TempDir()
	reopen := func() *Vault {
		v, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := reopen()
	if v.State() != "new" {
		t.Fatal(v.State())
	}
	if err := v.Protect("segretissima"); err != nil {
		t.Fatal(err)
	}
	if err := v.Update(func(c *model.Config) error { c.Hosts = []model.Host{{ID: "1", Password: "hunter2-abc"}}; return nil }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(v.path())
	if bytes.Contains(b, []byte("hunter2")) {
		t.Fatal("password in clear on disk")
	}
	v = reopen()
	if _, err := v.Get(); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if err := v.Protect("altra-password"); !errors.Is(err, ErrLocked) {
		t.Fatal("a locked vault was re-keyed")
	}
	if err := v.Unlock("no"); !errors.Is(err, ErrWrongPassword) {
		t.Fatal(err)
	}
	if err := v.Unlock("segretissima"); err != nil {
		t.Fatal(err)
	}
	if err := v.Protect(""); err != nil {
		t.Fatal(err)
	}
	v = reopen()
	c, err := v.Get()
	if err != nil || c.Hosts[0].Password != "hunter2-abc" {
		t.Fatal(c, err)
	}
}
