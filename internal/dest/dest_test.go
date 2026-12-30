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

func TestDeleteLeavesNoEmptyFolders(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	f := &Folder{root}
	if err := f.Check(ctx, true); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "a")
	os.WriteFile(src, []byte("ciao"), 0o600)
	there := func(n string) bool { _, err := os.Lstat(filepath.Join(root, n)); return err == nil }
	for _, n := range []string{"h/j/a", "h/j/a.sha256", "h/k/b", "g/j/c"} {
		if err := f.Put(ctx, n, src, nil); err != nil {
			t.Fatal(err)
		}
	}
	del := func(n string) {
		t.Helper()
		if err := f.Delete(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if del("h/j/a"); !there("h/j/a.sha256") {
		t.Fatal("a folder still in use was emptied")
	}
	if del("h/j/a.sha256"); there("h/j") || !there("h/k/b") {
		t.Fatal("only the empty folder must go")
	}
	os.WriteFile(filepath.Join(root, "g/notes.txt"), []byte("mine"), 0o600)
	if del("g/j/c"); there("g/j") || !there("g/notes.txt") {
		t.Fatal("a file of the user must keep its folder")
	}
	// A host folder moved elsewhere and linked must keep its link.
	os.Mkdir(filepath.Join(root, "real"), 0o700)
	if os.Symlink("real", filepath.Join(root, "l")) == nil {
		if err := f.Put(ctx, "l/j/a", src, nil); err != nil {
			t.Fatal(err)
		}
		if del("l/j/a"); there("l/j") || !there("l") {
			t.Fatal("link lost")
		}
	}
	if del("h/k/b"); there("h") || !there(Marker) {
		t.Fatal("host folder left, or the destination damaged")
	}
	if del("h/k/b"); !there("") {
		t.Fatal("destination removed")
	}
}

// Backups running while others are deleted must never lose their folder.
func TestDeleteWhileSaving(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	f := &Folder{root}
	f.Check(ctx, true)
	src := filepath.Join(t.TempDir(), "a")
	os.WriteFile(src, []byte("ciao"), 0o600)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				f.Delete(ctx, "h/j/other")
			}
		}
	}()
	for range 300 {
		if err := f.Put(ctx, "h/j/a", src, nil); err != nil {
			t.Error(err)
			break
		}
		f.Delete(ctx, "h/j/a")
	}
	close(stop)
	<-done
}
