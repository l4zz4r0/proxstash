// Package dest stores archives in folders, on Samba shares, on SFTP servers and in S3 buckets.
package dest

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
	"proxstash/internal/remote"
)

type Item struct {
	Name string // slash separated, relative to the destination
	Size int64
	Time time.Time
}

type Store interface {
	// Check proves that files can be written, read back and deleted.
	// With init it may also create the folder.
	Check(ctx context.Context, init bool) error
	Put(ctx context.Context, name, local string, progress func(int64)) error
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
	List(ctx context.Context) ([]Item, error)
	Delete(ctx context.Context, name string) error
	Close() error
}

const probe = ".proxstash-test"

func Open(ctx context.Context, d *model.Dest) (Store, error) {
	switch d.Type {
	case "folder":
		return &Folder{root: remote.Expand(d.Path)}, nil
	case "sftp":
		c, err := remote.Dial(ctx, remote.DestTarget(d))
		if err != nil {
			return nil, err
		}
		s, err := sftp.NewClient(c.SSH(), sftp.UseConcurrentWrites(true))
		if err != nil {
			c.Close()
			return nil, i18n.Errorf("the server does not offer SFTP: %w", err)
		}
		root := strings.TrimSuffix(d.Path, "/")
		if root == "" {
			root = "."
			if strings.HasPrefix(d.Path, "/") {
				root = "/"
			}
		}
		return &SFTP{c: c, s: s, root: root}, nil
	case "smb":
		f, err := openSMB(ctx, d)
		if err != nil {
			return nil, err
		}
		return f, nil
	case "s3":
		return newS3(d)
	}
	return nil, i18n.Errorf("unknown destination type: %q", d.Type)
}

type progressReader struct {
	ctx context.Context
	r   io.Reader
	on  func(int64)
}

func (p progressReader) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(b)
	if p.on != nil {
		p.on(int64(n))
	}
	return n, err
}

// folders lists the folders an archive leaves empty when it is the last one of
// its backup: that of the backup, then that of the host.
func folders(name string) []string {
	if strings.Count(name, "/") != 2 {
		return nil
	}
	job := path.Dir(name)
	return []string{job, path.Dir(job)}
}

// inFolder makes the folder of a file and runs use, which must put something in
// it. It tries again if a deletion removed the still empty folder in between.
func inFolder(mkdir, use func() error) (err error) {
	for range 10 {
		if err = mkdir(); err == nil {
			err = use()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return err
}

// ---- local folders, including mounted network shares and external disks

type Folder struct{ root string }

// Marker proves that the intended disk is mounted. Without it a backup to an
// unplugged disk would silently fill the empty mount point on the system disk.
const Marker = ".proxstash"

// oldMarker is the one written before the program was renamed, still accepted.
const oldMarker = ".proxcustode"

var ErrNotMounted = i18n.New("the folder does not contain the ProxStash marker: disk disconnected or share not mounted? If the folder is right, open the destination and press “Check and save” again")

func (f *Folder) Root() string { return f.root }

func (f *Folder) ready() error {
	_, err := os.Stat(filepath.Join(f.root, Marker))
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(f.root, oldMarker)); err == nil {
			return nil
		}
		return ErrNotMounted
	}
	return err
}

func (f *Folder) Check(_ context.Context, init bool) error {
	if !filepath.IsAbs(f.root) {
		return i18n.New("give the full path of the folder")
	}
	if init {
		if err := os.MkdirAll(f.root, 0o700); err != nil {
			return err
		}
		m := filepath.Join(f.root, Marker)
		if _, err := os.Stat(m); errors.Is(err, fs.ErrNotExist) {
			if err := os.WriteFile(m, []byte("ProxStash destination. Do not delete this file.\n"), 0o600); err != nil {
				return err
			}
		}
	}
	if err := f.ready(); err != nil {
		return err
	}
	p := filepath.Join(f.root, probe)
	if err := os.WriteFile(p, []byte("ok"), 0o600); err != nil {
		return err
	}
	return os.Remove(p)
}

func (f *Folder) path(name string) (string, error) {
	l, err := filepath.Localize(name)
	if err != nil {
		return "", i18n.Errorf("invalid name: %q", name)
	}
	return filepath.Join(f.root, l), nil
}

// Staging returns a scratch folder on the same disk, so Adopt can just rename.
func (f *Folder) Staging() (string, error) {
	if err := f.ready(); err != nil {
		return "", err
	}
	d := filepath.Join(f.root, ".incoming")
	return d, os.MkdirAll(d, 0o700)
}

// Adopt moves a finished staging file into place.
func (f *Folder) Adopt(local, name string) error {
	if err := f.ready(); err != nil {
		return err
	}
	p, err := f.path(name)
	if err != nil {
		return err
	}
	return inFolder(func() error { return os.MkdirAll(filepath.Dir(p), 0o700) }, func() error { return os.Rename(local, p) })
}

func (f *Folder) Put(ctx context.Context, name, local string, progress func(int64)) error {
	if err := f.ready(); err != nil {
		return err
	}
	p, err := f.path(name)
	if err != nil {
		return err
	}
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := p + ".partial"
	var out *os.File
	err = inFolder(func() error { return os.MkdirAll(filepath.Dir(p), 0o700) }, func() (err error) {
		out, err = os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		return err
	})
	if err != nil {
		return err
	}
	_, err = io.CopyBuffer(struct{ io.Writer }{out}, progressReader{ctx, in, progress}, make([]byte, 1<<20))
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func (f *Folder) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	p, err := f.path(name)
	if err != nil {
		return nil, 0, err
	}
	h, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	st, err := h.Stat()
	if err != nil {
		h.Close()
		return nil, 0, err
	}
	return h, st.Size(), nil
}

func (f *Folder) List(ctx context.Context) ([]Item, error) {
	if err := f.ready(); err != nil {
		return nil, err
	}
	var out []Item
	err := filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == f.root {
				return err
			}
			return nil // an unreadable foreign folder must not hide our archives
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(f.root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			// Archives live exactly two levels down: host/job/file.
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || strings.Count(rel, "/") >= 2) {
				return fs.SkipDir
			}
			return nil
		}
		if i, err := d.Info(); err == nil && i.Mode().IsRegular() {
			out = append(out, Item{rel, i.Size(), i.ModTime()})
		}
		return nil
	})
	return out, err
}

func (f *Folder) Delete(_ context.Context, name string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, d := range folders(name) {
		// Remove refuses a folder that is not empty. A link must stay.
		d := filepath.Join(f.root, filepath.FromSlash(d))
		if i, err := os.Lstat(d); err != nil || !i.IsDir() || os.Remove(d) != nil {
			break
		}
	}
	return nil
}
func (f *Folder) Close() error { return nil }

// ---- SFTP

type SFTP struct {
	c    *remote.Client
	s    *sftp.Client
	root string
}

func (f *SFTP) Check(_ context.Context, init bool) error {
	if init {
		if err := f.s.MkdirAll(f.root); err != nil {
			return i18n.Errorf("the remote folder cannot be created: %w", err)
		}
	}
	p := path.Join(f.root, probe)
	h, err := f.s.Create(p)
	if err != nil {
		return i18n.Errorf("the remote folder is not writable: %w", err)
	}
	h.Close()
	return f.s.Remove(p)
}

func (f *SFTP) Put(ctx context.Context, name, local string, progress func(int64)) error {
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	p := path.Join(f.root, name)
	tmp := p + ".partial"
	var out *sftp.File
	err = inFolder(func() error { return f.s.MkdirAll(path.Dir(p)) }, func() (err error) {
		out, err = f.s.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
		return err
	})
	if err != nil {
		return err
	}
	_ = f.s.Chmod(tmp, 0o600)
	_, err = out.ReadFromWithConcurrency(progressReader{ctx, in, progress}, 32)
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		var rs os.FileInfo
		if rs, err = f.s.Stat(tmp); err == nil && rs.Size() != st.Size() {
			err = i18n.Errorf("incomplete copy: %d bytes of %d", rs.Size(), st.Size())
		}
	}
	if err == nil {
		if err = f.s.PosixRename(tmp, p); err != nil {
			_ = f.s.Remove(p)
			err = f.s.Rename(tmp, p)
		}
	}
	if err != nil {
		_ = f.s.Remove(tmp)
	}
	return err
}

func (f *SFTP) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	h, err := f.s.Open(path.Join(f.root, name))
	if err != nil {
		return nil, 0, err
	}
	st, err := h.Stat()
	if err != nil {
		h.Close()
		return nil, 0, err
	}
	return h, st.Size(), nil
}

func (f *SFTP) List(ctx context.Context) ([]Item, error) {
	var out []Item
	var walk func(rel string, depth int) error
	walk = func(rel string, depth int) error {
		l, err := f.s.ReadDirContext(ctx, path.Join(f.root, rel))
		if err != nil {
			if depth == 0 {
				return err
			}
			return ctx.Err()
		}
		for _, i := range l {
			n := path.Join(rel, i.Name())
			if i.IsDir() && depth < 2 && !strings.HasPrefix(i.Name(), ".") {
				if err := walk(n, depth+1); err != nil {
					return err
				}
			} else if i.Mode().IsRegular() {
				out = append(out, Item{n, i.Size(), i.ModTime()})
			}
		}
		return nil
	}
	return out, walk("", 0)
}

func (f *SFTP) Delete(_ context.Context, name string) error {
	if err := f.s.Remove(path.Join(f.root, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, d := range folders(name) {
		if f.s.RemoveDirectory(path.Join(f.root, d)) != nil {
			break // not empty
		}
	}
	return nil
}

func (f *SFTP) Close() error { f.s.Close(); return f.c.Close() }
