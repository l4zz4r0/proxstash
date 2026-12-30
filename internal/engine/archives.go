package engine

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"proxstash/internal/archive"
	"proxstash/internal/dest"
	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

type Archive struct {
	archive.Name
	Path     string `json:"path"`
	File     string `json:"file"`
	Host     string `json:"host"`     // folder name
	HostName string `json:"hostName"` // name chosen by the user
	Label    string `json:"label"`
	JobID    string `json:"jobId"`
	Size     int64  `json:"size"`
}

// ListArchives recognises this program's files at a destination, newest first.
func ListArchives(ctx context.Context, s dest.Store) ([]Archive, error) {
	items, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []Archive{}
	for _, it := range items {
		p := strings.Split(it.Name, "/")
		if len(p) != 3 {
			continue
		}
		n, ok := archive.ParseName(p[2])
		i := strings.LastIndexByte(p[1], '-')
		if !ok || i < 0 {
			continue
		}
		out = append(out, Archive{Name: n, Path: it.Name, File: p[2], Host: p[0], Label: p[1][:i], JobID: p[1][i+1:], Size: it.Size})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Time.After(out[b].Time) })
	return out, nil
}

// NameHosts gives each archive the current name of its host. The backup that made
// it is the best evidence, because it survives a change of name; the folder is next.
func NameHosts(l []Archive, c *model.Config) {
	folders := map[string]string{}
	for _, h := range c.Hosts {
		folders[model.Slug(h.Name)] = h.Name
	}
	for i := range l {
		a := &l[i]
		a.HostName = a.Host
		if n := folders[a.Host]; n != "" {
			a.HostName = n
		}
		if j := c.Job(a.JobID); j != nil {
			if h := c.Host(j.HostID); h != nil {
				a.HostName = h.Name
			}
		}
	}
}

// CheckPath accepts only paths ListArchives could have produced.
func CheckPath(p string) error {
	s := strings.Split(p, "/")
	if len(s) == 3 && path.Clean(p) == p && s[0] != "" && s[0] != ".." && !strings.Contains(p, `\`) {
		if _, ok := archive.ParseName(s[2]); ok {
			return nil
		}
	}
	return i18n.New("invalid archive")
}

// VerifyArchive reads an archive back in full and checks it.
func VerifyArchive(ctx context.Context, s dest.Store, name, pass string) (string, error) {
	want := ""
	if r, _, err := s.Open(ctx, name+".sha256"); err == nil {
		b, _ := io.ReadAll(io.LimitReader(r, 1024))
		r.Close()
		if f := strings.Fields(string(b)); len(f) > 0 {
			want = f[0]
		}
	}
	r, _, err := s.Open(ctx, name)
	if err != nil {
		return "", err
	}
	defer r.Close()
	m := archive.NewMeter(io.Discard, nil)
	tee := bufio.NewReaderSize(io.TeeReader(r, m), 1<<20)
	n, _ := archive.ParseName(path.Base(name))
	msg := ""
	inside := !n.Encrypted || pass != ""
	switch {
	case !inside:
		msg = i18n.T("Checksum correct. The content was not checked: the passphrase is missing")
	case n.Kind == "config":
		c, err := archive.Verify(tee, name, pass)
		if err != nil {
			return "", err
		}
		msg = i18n.Sprintf("Archive intact: %d files checked one by one", c)
	default:
		p, err := archive.Decrypt(tee, name, pass)
		if err != nil {
			return "", err
		}
		h := make([]byte, 4)
		if _, err := io.ReadFull(p, h); err != nil || !bytes.Equal(h, zstdMagic) {
			return "", i18n.New("damaged archive: content not recognised")
		}
		if _, err := io.Copy(io.Discard, p); err != nil {
			return "", i18n.Errorf("damaged archive: %w", err)
		}
		msg = i18n.T("Archive identical to the one saved")
	}
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return "", err
	}
	if want == "" {
		if n.Kind != "config" || !inside {
			return "", i18n.New("the .sha256 file is missing: the archive cannot be compared")
		}
		return msg, nil
	}
	if m.Sum() != want {
		return "", i18n.New("the archive changed since it was saved: different checksum")
	}
	return msg, nil
}

// SaveCopy writes a decrypted copy into a local folder and returns its path.
func SaveCopy(ctx context.Context, s dest.Store, name, pass, dir string) (string, error) {
	r, _, err := s.Open(ctx, name)
	if err != nil {
		return "", err
	}
	defer r.Close()
	p, err := archive.Decrypt(r, name, pass)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	out := filepath.Join(dir, strings.TrimSuffix(path.Base(name), ".age"))
	if _, err := os.Lstat(out); err == nil {
		return "", i18n.Errorf("%s already exists", out)
	}
	f, err := os.CreateTemp(dir, ".proxstash-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, p)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	return out, os.Rename(f.Name(), out)
}
