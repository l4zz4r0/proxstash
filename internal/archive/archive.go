// Package archive writes and reads the backup files.
//
// A configuration backup is a plain .tar.gz holding files/ (the host's files),
// inventory/ (command output) and manifest.json. With encryption it is wrapped
// in the standard age format, so it can be opened without this program.
package archive

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"

	"proxstash/internal/i18n"
)

var ErrPassphrase = i18n.New("wrong or missing passphrase for this archive")

type Entry struct {
	Path   string `json:"path"`
	Type   string `json:"type"` // file, link, dir, other
	Size   int64  `json:"size,omitempty"`
	Mode   int64  `json:"mode"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	MTime  int64  `json:"mtime"`
	SHA256 string `json:"sha256,omitempty"`
	Link   string `json:"link,omitempty"`
}

type Manifest struct {
	Format   int       `json:"format"`
	Program  string    `json:"program"`
	Host     string    `json:"host"`
	Address  string    `json:"address"`
	Roles    []string  `json:"roles"`
	Version  string    `json:"version"`
	Created  time.Time `json:"created"`
	Warnings []string  `json:"warnings"`
	Entries  []Entry   `json:"entries"`
}

// Meter counts and hashes everything written through it.
type Meter struct {
	W  io.Writer
	N  int64
	h  hash.Hash
	On func(n int64)
}

func NewMeter(w io.Writer, on func(int64)) *Meter { return &Meter{W: w, h: sha256.New(), On: on} }
func (m *Meter) Write(p []byte) (int, error) {
	n, err := m.W.Write(p)
	m.h.Write(p[:n])
	m.N += int64(n)
	if m.On != nil {
		m.On(int64(n))
	}
	return n, err
}
func (m *Meter) Sum() string { return hex.EncodeToString(m.h.Sum(nil)) }

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// Encrypt wraps w with age when a passphrase is given.
func Encrypt(w io.Writer, passphrase string) (io.WriteCloser, error) {
	if passphrase == "" {
		return nopCloser{w}, nil
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	return age.Encrypt(w, r)
}

// Decrypt returns the plain content of an archive called name.
func Decrypt(r io.Reader, name, passphrase string) (io.Reader, error) {
	if !strings.HasSuffix(name, ".age") {
		return r, nil
	}
	if passphrase == "" {
		return nil, ErrPassphrase
	}
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	out, err := age.Decrypt(r, id)
	var no *age.NoIdentityMatchError
	if errors.As(err, &no) {
		return nil, ErrPassphrase
	}
	return out, err
}

// Writer builds a configuration archive.
type Writer struct {
	enc      io.WriteCloser
	gz       *gzip.Writer
	tw       *tar.Writer
	seen     map[string]bool
	Manifest Manifest
}

func NewWriter(w io.Writer, passphrase string, m Manifest) (*Writer, error) {
	enc, err := Encrypt(w, passphrase)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(enc)
	m.Format, m.Program, m.Warnings = 1, "ProxStash", []string{}
	return &Writer{enc: enc, gz: gz, tw: tar.NewWriter(gz), seen: map[string]bool{}, Manifest: m}, nil
}

func (w *Writer) AddBytes(name string, b []byte) error {
	h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(b)), Mode: 0o600, ModTime: w.Manifest.Created}
	if err := w.tw.WriteHeader(h); err != nil {
		return err
	}
	_, err := w.tw.Write(b)
	return err
}

// AddTar copies a tar stream under files/ and records every entry.
func (w *Writer) AddTar(r io.Reader, onFile func(string)) (int, error) {
	tr := tar.NewReader(r)
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return files, i18n.Errorf("stream from the host interrupted or invalid: %w", err)
		}
		p := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if p == "" || w.seen[p] {
			continue
		}
		w.seen[p] = true
		e := Entry{Path: p, Mode: h.Mode, UID: h.Uid, GID: h.Gid, MTime: h.ModTime.Unix()}
		n := *h
		n.Name, n.Format = "files/"+p, tar.FormatPAX
		n.PAXRecords = nil
		switch h.Typeflag {
		case tar.TypeReg:
			e.Type, e.Size = "file", h.Size
		case tar.TypeLink:
			t := strings.TrimPrefix(path.Clean("/"+h.Linkname), "/")
			e.Type, e.Link = "link", "/"+t
			n.Linkname = "files/" + t
		case tar.TypeSymlink:
			e.Type, e.Link = "link", h.Linkname
		case tar.TypeDir:
			e.Type = "dir"
			n.Name += "/"
		default:
			e.Type = "other"
		}
		if err := w.tw.WriteHeader(&n); err != nil {
			return files, err
		}
		if e.Type == "file" {
			s := sha256.New()
			if _, err := io.Copy(io.MultiWriter(w.tw, s), tr); err != nil {
				return files, i18n.Errorf("reading /%s was interrupted: %w", p, err)
			}
			e.SHA256 = hex.EncodeToString(s.Sum(nil))
			files++
			if onFile != nil {
				onFile(p)
			}
		}
		w.Manifest.Entries = append(w.Manifest.Entries, e)
	}
}

func (w *Writer) Has(prefix string) bool {
	for _, e := range w.Manifest.Entries {
		if e.Type == "file" && strings.HasPrefix(e.Path, prefix) {
			return true
		}
	}
	return false
}

func (w *Writer) Close() error {
	b, err := json.MarshalIndent(w.Manifest, "", " ")
	if err != nil {
		return err
	}
	if err := w.AddBytes("manifest.json", b); err != nil {
		return err
	}
	if err := w.tw.Close(); err != nil {
		return err
	}
	if err := w.gz.Close(); err != nil {
		return err
	}
	return w.enc.Close()
}

// Walk decrypts an archive and visits each member. fn may return io.EOF to stop.
func Walk(r io.Reader, name, passphrase string, fn func(*tar.Header, io.Reader) error) error {
	p, err := Decrypt(r, name, passphrase)
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(p)
	if err != nil {
		return i18n.Errorf("damaged archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			// Reach the end of the gzip and age streams so their checks run.
			if _, err := io.Copy(io.Discard, gz); err != nil {
				return i18n.Errorf("damaged archive: %w", err)
			}
			return nil
		}
		if err != nil {
			return i18n.Errorf("damaged archive: %w", err)
		}
		if err := fn(h, tr); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func ReadManifest(r io.Reader, name, pass string) (*Manifest, map[string]int64, error) {
	var m *Manifest
	inv := map[string]int64{}
	err := Walk(r, name, pass, func(h *tar.Header, r io.Reader) error {
		if strings.HasPrefix(h.Name, "inventory/") {
			inv[h.Name] = h.Size
		}
		if h.Name != "manifest.json" {
			return nil
		}
		m = &Manifest{}
		return json.NewDecoder(r).Decode(m)
	})
	if err == nil && m == nil {
		err = i18n.New("incomplete archive: the manifest is missing")
	}
	return m, inv, err
}

// Verify re-hashes every file against the manifest.
func Verify(r io.Reader, name, pass string) (int, error) {
	got := map[string]string{}
	var m *Manifest
	err := Walk(r, name, pass, func(h *tar.Header, r io.Reader) error {
		if h.Name == "manifest.json" {
			m = &Manifest{}
			return json.NewDecoder(r).Decode(m)
		}
		if h.Typeflag == tar.TypeReg && strings.HasPrefix(h.Name, "files/") {
			s := sha256.New()
			if _, err := io.Copy(s, r); err != nil {
				return i18n.Errorf("damaged archive: %w", err)
			}
			got[strings.TrimPrefix(h.Name, "files/")] = hex.EncodeToString(s.Sum(nil))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if m == nil {
		return 0, i18n.New("incomplete archive: the manifest is missing")
	}
	n := 0
	for _, e := range m.Entries {
		if e.Type != "file" {
			continue
		}
		if got[e.Path] != e.SHA256 {
			return n, i18n.Errorf("the file /%s does not match the manifest", e.Path)
		}
		n++
	}
	return n, nil
}

// ReadMember copies one member (files/… or inventory/…) to w.
func ReadMember(r io.Reader, name, pass, member string, w io.Writer) error {
	found := false
	err := Walk(r, name, pass, func(h *tar.Header, r io.Reader) error {
		if h.Name != member || h.Typeflag != tar.TypeReg {
			return nil
		}
		found = true
		if _, err := io.Copy(w, r); err != nil {
			return err
		}
		return io.EOF
	})
	if err == nil && !found {
		err = i18n.New("file not present in the archive")
	}
	return err
}

// Extract writes members under dir. os.Root keeps every write inside dir, even
// if an archive contains hostile names or links. Returns files written and
// names that could not be recreated.
func Extract(r io.Reader, name, pass, dir string, prefixes []string) (int, []string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, nil, err
	}
	defer root.Close()
	want := func(n string) bool {
		if len(prefixes) == 0 {
			return true
		}
		for _, p := range prefixes {
			if n == p || strings.HasPrefix(n, strings.TrimSuffix(p, "/")+"/") {
				return true
			}
		}
		return false
	}
	n := 0
	skipped := []string{}
	err = Walk(r, name, pass, func(h *tar.Header, r io.Reader) error {
		m := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if m == "" || !want(m) {
			return nil
		}
		local := m
		if runtime.GOOS == "windows" {
			local = strings.Map(func(c rune) rune {
				if strings.ContainsRune(`<>:"|?*\`, c) {
					return '_'
				}
				return c
			}, m)
		}
		skip := func() { skipped = append(skipped, m) }
		if h.Typeflag == tar.TypeDir {
			if root.MkdirAll(local, 0o700) != nil {
				skip()
			}
			return nil
		}
		if d := path.Dir(local); d != "." {
			if root.MkdirAll(d, 0o700) != nil {
				skip()
				return nil
			}
		}
		switch h.Typeflag {
		case tar.TypeReg:
			_ = root.Remove(local)
			f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o700|0o600)
			if err != nil {
				skip()
				return nil
			}
			_, err = io.Copy(f, r)
			if e := f.Close(); err == nil {
				err = e
			}
			if err != nil {
				return err
			}
			_ = root.Chtimes(local, h.ModTime, h.ModTime)
			n++
		case tar.TypeSymlink:
			_ = root.Remove(local)
			if root.Symlink(h.Linkname, local) != nil {
				skip()
			}
		case tar.TypeLink:
			_ = root.Remove(local)
			if root.Link(path.Clean(h.Linkname), local) != nil {
				skip()
			}
		default:
			skip()
		}
		return nil
	})
	return n, skipped, err
}

type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // added, removed, changed
	Type string `json:"type"`
}

// Compare lists what differs from old to new. Directories and times are ignored.
func Compare(old, cur *Manifest) []Change {
	idx := func(m *Manifest) map[string]Entry {
		x := map[string]Entry{}
		for _, e := range m.Entries {
			if e.Type == "file" || e.Type == "link" {
				x[e.Path] = e
			}
		}
		return x
	}
	a, b := idx(old), idx(cur)
	out := []Change{}
	for p, e := range b {
		o, ok := a[p]
		if !ok {
			out = append(out, Change{p, "added", e.Type})
		} else if o.SHA256 != e.SHA256 || o.Link != e.Link || o.Mode != e.Mode || o.UID != e.UID || o.GID != e.GID || o.Type != e.Type {
			out = append(out, Change{p, "changed", e.Type})
		}
	}
	for p, e := range a {
		if _, ok := b[p]; !ok {
			out = append(out, Change{p, "removed", e.Type})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Names carry the group they belong to and the time, so that the archives can be
// recognised at a destination even without this program's own records.
var (
	reConfig = regexp.MustCompile(`^config_([a-z0-9-]+)_(\d{8}-\d{6})\.tar\.gz(\.age)?$`)
	reGuest  = regexp.MustCompile(`^vzdump-(qemu|lxc)-(\d+)-(\d{4}_\d\d_\d\d-\d\d_\d\d_\d\d)\.(vma|tar)\.zst(\.age)?$`)
)

type Name struct {
	Kind      string    `json:"kind"` // config, qemu, lxc
	Guest     int       `json:"guest"`
	Time      time.Time `json:"time"`
	Encrypted bool      `json:"encrypted"`
}

func (n Name) Group() string { return n.Kind + "/" + strconv.Itoa(n.Guest) }

func ConfigName(host string, t time.Time, enc bool) string {
	s := "config_" + host + "_" + t.Format("20060102-150405") + ".tar.gz"
	if enc {
		s += ".age"
	}
	return s
}

func GuestName(typ string, id int, t time.Time, enc bool) string {
	ext := "vma"
	if typ == "lxc" {
		ext = "tar"
	}
	s := fmt.Sprintf("vzdump-%s-%d-%s.%s.zst", typ, id, t.Format("2006_01_02-15_04_05"), ext)
	if enc {
		s += ".age"
	}
	return s
}

func ParseName(s string) (Name, bool) {
	if m := reConfig.FindStringSubmatch(s); m != nil {
		t, err := time.ParseInLocation("20060102-150405", m[2], time.Local)
		return Name{Kind: "config", Time: t, Encrypted: m[3] != ""}, err == nil
	}
	if m := reGuest.FindStringSubmatch(s); m != nil {
		t, err := time.ParseInLocation("2006_01_02-15_04_05", m[3], time.Local)
		id, e2 := strconv.Atoi(m[2])
		return Name{Kind: m[1], Guest: id, Time: t, Encrypted: m[5] != ""}, err == nil && e2 == nil
	}
	return Name{}, false
}
