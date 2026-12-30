package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"proxstash/internal/archive"
)

// local runs the scripts here, with the shell Proxmox uses when there is one.
type local struct{}

func (local) Pipe(script string, in io.Reader, out io.Writer) error {
	sh := "sh"
	if p, err := exec.LookPath("dash"); err == nil {
		sh = p
	}
	c := exec.Command(sh, "-c", "export LC_ALL=C\n"+script)
	var e bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = in, out, &e
	err := c.Run()
	var x *exec.ExitError
	if errors.As(err, &x) {
		return &ExitError{x.ExitCode(), strings.TrimSpace(e.String())}
	}
	return err
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func host(t *testing.T, files map[string]string) Restorer {
	t.Helper()
	if _, err := exec.LookPath("realpath"); err != nil {
		t.Skip("needs the GNU tools of a Proxmox host")
	}
	root := t.TempDir()
	for n, s := range files {
		p := filepath.Join(root, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return Restorer{local{}, root}
}

func file(p, s string, mode int64) archive.Entry {
	return archive.Entry{Path: p, Type: "file", SHA256: sum(s), Mode: mode, UID: os.Getuid(), GID: os.Getgid()}
}

// clean fails if anything but the given files is left.
func (r Restorer) clean(t *testing.T, want map[string]string) {
	t.Helper()
	n := 0
	filepath.WalkDir(r.Root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
			rel, _ := filepath.Rel(r.Root, p)
			b, _ := os.ReadFile(p)
			if w, ok := want[rel]; !ok || w != string(b) {
				t.Errorf("unexpected %s: %q", rel, b)
			}
		}
		return nil
	})
	if n != len(want) {
		t.Errorf("%d files, want %d", n, len(want))
	}
}

func TestStates(t *testing.T) {
	odd := "etc/it's a \"name\" $x\nnew line"
	r := host(t, map[string]string{"etc/a": "one", odd: "two", "etc/empty": "", "etc/-dash": "x"})
	os.Symlink("a", filepath.Join(r.Root, "etc/link"))
	s, err := r.States([]string{"etc/a", odd, "etc/empty", "etc/-dash", "etc/link", "etc/none", "etc"})
	if err != nil {
		t.Fatal(err)
	}
	for p, w := range map[string]string{"etc/a": "one", odd: "two", "etc/empty": "", "etc/-dash": "x"} {
		if s[p].Kind != "file" || s[p].SHA256 != sum(w) || s[p].Mode != 0o640 || s[p].Size != int64(len(w)) {
			t.Errorf("%q: %+v", p, s[p])
		}
	}
	if s["etc/link"].Kind != "other" || s["etc"].Kind != "other" || s["etc/none"].Kind != "missing" {
		t.Errorf("%+v", s)
	}
	if s, err := r.States(nil); err != nil || len(s) != 0 {
		t.Error(s, err)
	}
	// Longer than any command line may be.
	many := []string{"etc/a"}
	for range 20000 {
		many = append(many, "etc/"+strings.Repeat("x", 100))
	}
	if s, err := r.States(many); err != nil || s["etc/a"].SHA256 != sum("one") {
		t.Error("long list", err)
	}
}

func TestWrite(t *testing.T) {
	r := host(t, map[string]string{"etc/a b's": "old"})
	if _, err := r.Write(file("etc/a b's", "new", 0o604), nil, sum("old"), strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	if i, _ := os.Stat(filepath.Join(r.Root, "etc/a b's")); i.Mode() != 0o604 {
		t.Error(i.Mode())
	}
	r.clean(t, map[string]string{"etc/a b's": "new"})

	// A new file in new folders, then away again.
	dirs := []archive.Entry{{Path: "etc", Mode: 0o755}, {Path: "etc/x", Mode: 0o750, UID: os.Getuid(), GID: os.Getgid()}, {Path: "etc/x/y", Mode: 0o1711, UID: os.Getuid(), GID: os.Getgid()}}
	made, err := r.Write(file("etc/x/y/f", "z", 0o600), dirs, "missing", strings.NewReader("z"))
	if err != nil || strings.Join(made, ",") != "etc/x,etc/x/y" {
		t.Fatal(made, err)
	}
	if i, _ := os.Stat(filepath.Join(r.Root, "etc/x")); i.Mode().Perm() != 0o750 {
		t.Error(i.Mode())
	}
	if err := r.Remove("etc/x/y/f", sum("z"), made); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.Root, "etc/x")); !os.IsNotExist(err) {
		t.Error("folder left")
	}
	// A file at the top.
	if _, err := r.Write(file("top", "t", 0o600), nil, "missing", strings.NewReader("t")); err != nil {
		t.Error(err)
	}
}

// Whatever goes wrong, the old file stays and no scraps are left behind.
func TestWriteRefuses(t *testing.T) {
	is := map[string]string{"etc/a": "old", "other/k": "k"}
	r := host(t, is)
	try := func(what string, e archive.Entry, expect, content string) {
		t.Helper()
		if _, err := r.Write(e, nil, expect, strings.NewReader(content)); err == nil {
			t.Error(what + ": accepted")
		}
		r.clean(t, is)
	}
	try("connection cut", file("etc/a", "new content", 0o600), sum("old"), "new con")
	try("changed meanwhile", file("etc/a", "new", 0o600), sum("older"), "new")
	try("appeared meanwhile", file("etc/a", "new", 0o600), "missing", "new")
	try("vanished meanwhile", file("etc/b", "new", 0o600), sum("old"), "new")
	try("no folder", file("etc/no/b", "new", 0o600), "missing", "new")
	os.Symlink("../other", filepath.Join(r.Root, "etc/l"))
	try("linked folder", file("etc/l/k", "new", 0o600), sum("k"), "new")
	os.Symlink("a", filepath.Join(r.Root, "etc/s"))
	try("linked file", file("etc/s", "new", 0o600), sum("old"), "new")
	os.Mkdir(filepath.Join(r.Root, "etc/d"), 0o755)
	try("folder in its place", file("etc/d", "new", 0o600), "other", "new")
	if err := r.Remove("etc/a", sum("new"), nil); !errors.Is(err, ErrChanged) {
		t.Error(err)
	}
	r.clean(t, is)
}

func TestTar(t *testing.T) {
	r := host(t, map[string]string{"etc/a": "one", "etc/b c": "two", "etc/d/e": "no"})
	var b bytes.Buffer
	if err := r.Tar([]string{"etc/a", "etc/b c"}, &b); err != nil {
		t.Fatal(err)
	}
	a, _ := archive.NewWriter(io.Discard, "", archive.Manifest{})
	if n, err := a.AddTar(&b, nil); err != nil || n != 2 || a.Manifest.Entries[1].Path != "etc/b c" || a.Manifest.Entries[1].SHA256 != sum("two") {
		t.Fatal(n, err, a.Manifest.Entries)
	}
	if err := r.Tar([]string{"etc/a", "etc/none"}, io.Discard); err == nil {
		t.Error("a missing file must be an error")
	}
}
