package dest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFolderRefusesUnmountedDisk(t *testing.T) {
	ctx, root := context.Background(), filepath.Join(t.TempDir(), "disco")
	f := &Folder{root}
	src := filepath.Join(t.TempDir(), "a")
	os.WriteFile(src, []byte("ciao"), 0o600)
	if err := f.Check(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := f.Put(ctx, "h/j/a", src, nil); err != nil {
		t.Fatal(err)
	}
	if l, err := f.List(ctx); err != nil || len(l) != 2 { // the archive and the marker
		t.Fatal(l, err)
	}
	// An unplugged disk leaves an empty mount point.
	os.RemoveAll(root)
	os.Mkdir(root, 0o700)
	if err := f.Put(ctx, "h/j/b", src, nil); !errors.Is(err, ErrNotMounted) {
		t.Fatal(err)
	}
	if _, err := f.Staging(); !errors.Is(err, ErrNotMounted) {
		t.Fatal(err)
	}
	for _, n := range []string{"../x", "/x", "a/../../x"} {
		if _, err := f.path(n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}
