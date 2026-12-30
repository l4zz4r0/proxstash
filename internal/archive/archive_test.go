package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func build(t *testing.T, pass string, files map[string]string) []byte {
	t.Helper()
	var src, out bytes.Buffer
	tw := tar.NewWriter(&src)
	for n, c := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "./" + n, Mode: 0o640, Size: int64(len(c)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(c))
	}
	tw.Close()
	w, err := NewWriter(&out, pass, Manifest{Host: "pve", Created: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.AddTar(&src, nil); err != nil || n != len(files) {
		t.Fatal(n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRoundTrip(t *testing.T) {
	for _, pass := range []string{"", "una passphrase lunga"} {
		name := ConfigName("pve", time.Now(), pass != "")
		b := build(t, pass, map[string]string{"etc/hosts": "a\n", "etc/pve/storage.cfg": "dir: local\n"})
		if pass != "" && bytes.Contains(b, []byte("storage.cfg")) {
			t.Fatal("not encrypted")
		}
		if n, err := Verify(bytes.NewReader(b), name, pass); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if pass != "" {
			for _, p := range []string{"", "sbagliata sbagliata"} {
				if _, err := Verify(bytes.NewReader(b), name, p); !errors.Is(err, ErrPassphrase) {
					t.Fatalf("wrong passphrase: %v", err)
				}
			}
		}
		for _, cut := range []int{len(b) / 2, len(b) - 3} {
			if _, err := Verify(bytes.NewReader(b[:cut]), name, pass); err == nil {
				t.Fatal("truncated archive accepted")
			}
		}
		dir := t.TempDir()
		if n, _, err := Extract(bytes.NewReader(b), name, pass, dir, []string{"files/etc/pve"}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if c, _ := os.ReadFile(filepath.Join(dir, "files/etc/pve/storage.cfg")); string(c) != "dir: local\n" {
			t.Fatalf("%q", c)
		}
	}
}

func TestHostileArchiveStaysInside(t *testing.T) {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	parent := t.TempDir()
	tw.WriteHeader(&tar.Header{Name: "files/link", Typeflag: tar.TypeSymlink, Linkname: parent})
	for _, n := range []string{"files/link/fuori", "../../fuori", "/fuori"} {
		tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Size: 1, Mode: 0o600})
		tw.Write([]byte("x"))
	}
	tw.Close()
	gz.Close()
	if _, _, err := Extract(&b, "x.tar.gz", "", filepath.Join(parent, "dentro"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(parent, "fuori")); err == nil {
		t.Fatal("a file escaped the target folder")
	}
}

func TestCompareAndDiff(t *testing.T) {
	m := func(f map[string]string) *Manifest {
		x, _, err := ReadManifest(bytes.NewReader(build(t, "", f)), "a.tar.gz", "")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	c := Compare(m(map[string]string{"a": "1", "b": "1", "c": "1"}), m(map[string]string{"a": "1", "b": "2", "d": "1"}))
	if len(c) != 3 || c[0].Kind != "changed" || c[1].Kind != "removed" || c[2].Kind != "added" {
		t.Fatalf("%+v", c)
	}
	d, ok := Diff([]byte("1\n2\n3\n"), []byte("1\nX\n3\n"))
	var s []string
	for _, l := range d {
		s = append(s, l.Op+l.Text)
	}
	if !ok || strings.Join(s, ",") != " 1,-2,+X, 3" {
		t.Fatal(s)
	}
}

func TestNames(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, s := range []string{ConfigName("pve-1", now, true), GuestName("qemu", 100, now, false), GuestName("lxc", 101, now, true)} {
		n, ok := ParseName(s)
		if !ok || !n.Time.Equal(now) {
			t.Errorf("%s -> %+v", s, n)
		}
	}
	if _, ok := ParseName("config_pve_20261229-020000.tar.gz.sha256"); ok {
		t.Error("sidecar taken for an archive")
	}
}
