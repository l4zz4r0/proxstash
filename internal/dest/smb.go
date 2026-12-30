package dest

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cloudsoda/go-smb2"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

// SMB stores archives in a Windows or Samba share, without mounting it.
type SMB struct {
	d    model.Dest
	conn net.Conn
	sess *smb2.Session
	sh   *smb2.Share
}

// NormalizeSMB accepts the ways people write a share, such as \\nas\backup\dir,
// smb://nas/backup or a DOMAIN\user name, and splits them into their fields.
func NormalizeSMB(d *model.Dest) error {
	a := strings.ReplaceAll(strings.TrimSpace(d.Address), `\`, "/")
	if len(a) > 4 && strings.EqualFold(a[:4], "smb:") {
		a = a[4:]
	}
	parts := strings.FieldsFunc(a, func(r rune) bool { return r == '/' })
	d.Share = strings.Trim(strings.ReplaceAll(strings.TrimSpace(d.Share), `\`, "/"), "/")
	d.Path = strings.Trim(strings.ReplaceAll(strings.TrimSpace(d.Path), `\`, "/"), "/")
	if len(parts) == 0 {
		return i18n.New("the server address is missing")
	}
	d.Address = parts[0]
	if len(parts) > 1 && d.Share == "" {
		d.Share = parts[1]
		if d.Path == "" {
			d.Path = strings.Join(parts[2:], "/")
		}
	}
	// A folder typed together with the share name.
	if s, rest, ok := strings.Cut(d.Share, "/"); ok {
		d.Share, d.Path = s, strings.Trim(rest+"/"+d.Path, "/")
	}
	if d.Share == "" {
		return i18n.New("the share name is missing")
	}
	for _, p := range strings.Split(d.Path, "/") {
		if p == ".." || p == "." {
			return i18n.New("the folder cannot contain “..”")
		}
	}
	if dom, user, ok := strings.Cut(d.User, `\`); ok {
		d.Domain, d.User = dom, user
	}
	if d.User == "" {
		return i18n.New("a user is needed: guest access is not supported")
	}
	return nil
}

func smbError(err error) error {
	var r *smb2.ResponseError
	if !errors.As(err, &r) {
		if errors.Is(err, fs.ErrPermission) {
			return i18n.New("the user lacks the necessary permissions on this share")
		}
		return err
	}
	switch r.Code {
	case 0xC000006D, 0xC000006A, 0xC0000064:
		return i18n.New("access denied: check user and password")
	case 0xC0000072, 0xC0000234:
		return i18n.New("the user is disabled or locked on the server")
	case 0xC0000071, 0xC0000224:
		return i18n.New("the user's password has expired on the server")
	case 0xC00000CC:
		return i18n.New("this share does not exist on the server: check the name")
	case 0xC0000022:
		return i18n.New("the user lacks the necessary permissions on this share")
	case 0xC000007F, 0xC0000044:
		return i18n.New("no space left on the share")
	}
	return err
}

func (f *SMB) dial(ctx context.Context) error {
	port := f.d.Port
	if port == 0 {
		port = 445
	}
	addr := net.JoinHostPort(strings.Trim(f.d.Address, "[]"), strconv.Itoa(port))
	conn, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return i18n.Errorf("%s cannot be reached: %w", addr, err)
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Signing is mandatory, so nobody on the network can alter the traffic.
	d := &smb2.Dialer{Negotiator: smb2.Negotiator{RequireMessageSigning: true},
		Initiator: &smb2.NTLMInitiator{User: f.d.User, Password: f.d.Password, Domain: f.d.Domain}}
	s, err := d.DialConn(c, conn, f.d.Address)
	if err != nil {
		conn.Close()
		if e := smbError(err); e != err {
			return e
		}
		return i18n.Errorf("the server does not accept the SMB connection: %w", err)
	}
	sh, err := s.WithContext(c).Mount(f.d.Share)
	if err != nil {
		conn.Close()
		return smbError(err)
	}
	f.conn, f.sess, f.sh = conn, s, sh
	return nil
}

func openSMB(ctx context.Context, d *model.Dest) (*SMB, error) {
	f := &SMB{d: *d}
	if err := NormalizeSMB(&f.d); err != nil {
		return nil, err
	}
	return f, f.dial(ctx)
}

// share returns a live connection. Servers drop idle ones, and a large guest can
// take hours to arrive before it is copied here.
func (f *SMB) share(ctx context.Context) (*smb2.Share, error) {
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	err := f.sess.WithContext(c).Echo()
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		f.conn.Close()
		if err := f.dial(ctx); err != nil {
			return nil, err
		}
	}
	return f.sh.WithContext(ctx), nil
}

func (f *SMB) path(name string) string { return path.Join(f.d.Path, name) }

func mkdirSMB(sh *smb2.Share, dir string) error {
	if dir == "" || dir == "." {
		return nil
	}
	return sh.MkdirAll(dir, 0o700)
}

func (f *SMB) Check(ctx context.Context, init bool) error {
	sh, err := f.share(ctx)
	if err != nil {
		return err
	}
	if init {
		if err := mkdirSMB(sh, f.d.Path); err != nil {
			return i18n.Errorf("the folder cannot be created: %w", smbError(err))
		}
	}
	p := f.path(probe)
	if err := sh.WriteFile(p, []byte("ok"), 0o600); err != nil {
		return i18n.Errorf("the folder is not writable: %w", smbError(err))
	}
	return smbError(sh.Remove(p))
}

func (f *SMB) Put(ctx context.Context, name, local string, progress func(int64)) error {
	sh, err := f.share(ctx)
	if err != nil {
		return err
	}
	// A cancelled context would also prevent closing and removing the unfinished
	// file, so cancellation is checked between blocks instead. If the server does
	// not answer at all, the connection is dropped.
	sh = sh.WithContext(context.WithoutCancel(ctx))
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			f.conn.Close()
		}
	}()
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	p := f.path(name)
	tmp := p + ".partial"
	var out *smb2.File
	err = inFolder(func() error { return mkdirSMB(sh, path.Dir(p)) }, func() (err error) {
		out, err = sh.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		return err
	})
	if err != nil {
		return smbError(err)
	}
	_, err = io.CopyBuffer(struct{ io.Writer }{out}, progressReader{ctx, in, progress}, make([]byte, 1<<20))
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		var rs os.FileInfo
		if rs, err = sh.Stat(tmp); err == nil && rs.Size() != st.Size() {
			err = i18n.Errorf("incomplete copy: %d bytes of %d", rs.Size(), st.Size())
		}
	}
	if err == nil {
		err = sh.Rename(tmp, p)
	}
	if err != nil {
		_ = sh.Remove(tmp)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return smbError(err)
}

func (f *SMB) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	sh, err := f.share(ctx)
	if err != nil {
		return nil, 0, err
	}
	h, err := sh.Open(f.path(name))
	if err != nil {
		return nil, 0, smbError(err)
	}
	st, err := h.Stat()
	if err != nil {
		h.Close()
		return nil, 0, smbError(err)
	}
	return h, st.Size(), nil
}

func (f *SMB) List(ctx context.Context) ([]Item, error) {
	sh, err := f.share(ctx)
	if err != nil {
		return nil, err
	}
	var out []Item
	var walk func(rel string, depth int) error
	walk = func(rel string, depth int) error {
		l, err := sh.ReadDir(f.path(rel))
		if err != nil {
			if depth == 0 {
				return smbError(err)
			}
			return ctx.Err() // an unreadable foreign folder must not hide our archives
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

func (f *SMB) Delete(ctx context.Context, name string) error {
	sh, err := f.share(ctx)
	if err != nil {
		return err
	}
	if err := sh.Remove(f.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return smbError(err)
	}
	for _, d := range folders(name) {
		// Look first: not every server refuses to delete a folder with files.
		if l, err := sh.ReadDir(f.path(d)); err != nil || len(l) > 0 || sh.Remove(f.path(d)) != nil {
			break
		}
	}
	return nil
}

func (f *SMB) Close() error {
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = f.sess.WithContext(c).Logoff()
	return f.conn.Close()
}
