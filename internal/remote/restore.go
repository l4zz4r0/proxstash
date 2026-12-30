package remote

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"proxstash/internal/archive"
	"proxstash/internal/i18n"
)

// State is a file as it is on the host now.
type State struct {
	Kind   string `json:"kind"` // file, missing, other
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Mode   int64  `json:"mode,omitempty"`
	UID    int    `json:"uid,omitempty"`
	GID    int    `json:"gid,omitempty"`
}

// Pipe runs a script with in as its standard input and out as its output.
func (c *Client) Pipe(script string, in io.Reader, out io.Writer) error {
	s, err := c.c.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	se := &tail{}
	s.Stdin, s.Stdout, s.Stderr = in, out, se
	err = s.Run(c.wrap("sh", script))
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return &ExitError{ee.ExitStatus(), se.String()}
	}
	if err != nil {
		return i18n.Errorf("connection lost: %w", err)
	}
	return nil
}

// Runner executes a script on a host.
type Runner interface {
	Pipe(script string, in io.Reader, out io.Writer) error
}

// Restorer reads and writes single files of a host. Root is / except in tests.
type Restorer struct {
	Run  Runner
	Root string
}

func (r Restorer) cd() string {
	return "cd " + Quote(r.Root) + " || exit 9\nroot=$(pwd -P); root=${root%/}\n"
}

// Cluster tells whether the host belongs to a cluster and whether /etc/pve is
// the live file system of Proxmox, rather than the empty folder beneath it.
func (r Restorer) Cluster() (member, mounted bool, err error) {
	var b bytes.Buffer
	err = r.Run.Pipe(r.cd()+`if [ -e etc/pve/corosync.conf ] || [ -e etc/corosync/corosync.conf ]; then echo member; fi
if mountpoint -q etc/pve; then echo mounted; fi`, strings.NewReader(""), &b)
	return strings.Contains(b.String(), "member"), strings.Contains(b.String(), "mounted"), err
}

func list(paths []string) io.Reader {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString("./" + p + "\x00")
	}
	return strings.NewReader(b.String())
}

// States describes the given files, without following links.
func (r Restorer) States(paths []string) (map[string]State, error) {
	out := make(map[string]State, len(paths))
	for _, p := range paths {
		out[p] = State{Kind: "missing"}
	}
	var b bytes.Buffer
	// A missing file makes stat fail for that file only.
	if err := r.Run.Pipe(r.cd()+`command -v xargs >/dev/null || exit 8
xargs -0 -r stat --printf='%f %u %g %s %n\0' -- 2>/dev/null; true`, list(paths), &b); err != nil {
		return nil, err
	}
	var files []string
	for _, l := range strings.Split(b.String(), "\x00") {
		f := strings.SplitN(l, " ", 5)
		if len(f) != 5 {
			continue
		}
		p := strings.TrimPrefix(f[4], "./")
		raw, err := strconv.ParseInt(f[0], 16, 64)
		if _, ok := out[p]; !ok || err != nil {
			continue
		}
		if raw&0o170000 != 0o100000 {
			out[p] = State{Kind: "other"}
			continue
		}
		s := State{Kind: "file", Mode: raw & 0o7777}
		s.UID, _ = strconv.Atoi(f[1])
		s.GID, _ = strconv.Atoi(f[2])
		s.Size, _ = strconv.ParseInt(f[3], 10, 64)
		out[p] = s
		files = append(files, p)
	}
	b.Reset()
	if err := r.Run.Pipe(r.cd()+`xargs -0 -r sha256sum -z -- 2>/dev/null; true`, list(files), &b); err != nil {
		return nil, err
	}
	for _, l := range strings.Split(b.String(), "\x00") {
		if len(l) > 66 {
			p := strings.TrimPrefix(l[66:], "./")
			if s, ok := out[p]; ok {
				s.SHA256 = l[:64]
				out[p] = s
			}
		}
	}
	for _, p := range files {
		if out[p].SHA256 == "" {
			out[p] = State{Kind: "other"} // it vanished or cannot be read
		}
	}
	return out, nil
}

// Read copies one file of the host to w.
func (r Restorer) Read(p string, w io.Writer) error {
	return r.Run.Pipe(r.cd()+"exec cat -- "+Quote("./"+p), strings.NewReader(""), w)
}

// Tar streams the given files as a tar archive.
func (r Restorer) Tar(paths []string, w io.Writer) error {
	return r.Run.Pipe(r.cd()+"exec tar --create --file=- --format=pax --numeric-owner --no-recursion --null --verbatim-files-from --files-from=-", list(paths), w)
}

// ErrChanged means that a file is no longer what it was when it was examined.
var ErrChanged = i18n.New("it changed on the host in the meantime, so it was left alone")

func explainWrite(err error) error {
	var e *ExitError
	if !errors.As(err, &e) {
		return err
	}
	switch e.Status {
	case 21:
		return i18n.Errorf("its folder cannot be created: %w", err)
	case 22:
		return i18n.New("its folder is now a link to another place, so it was left alone")
	case 23:
		return ErrChanged
	case 24:
		return i18n.Errorf("the new content cannot be written: %w", err)
	case 25:
		return i18n.New("the content arrived incomplete, so nothing was replaced")
	case 26:
		return i18n.Errorf("the file cannot be replaced: %w", err)
	case 27:
		return i18n.New("the file on the host is not the expected one after writing")
	}
	return err
}

// begin defines, for one file, its place and a way to tell its present content.
func (r Restorer) begin(p, expect string) string {
	return r.cd() + "p=" + Quote("./"+p) + " d=" + Quote("./"+path.Dir(p)) + " want=" + Quote(expect) + `
now() { if [ -L "$p" ]; then echo other; elif [ -f "$p" ]; then sha256sum < "$p" | cut -c1-64; elif [ -e "$p" ]; then echo other; else echo missing; fi; }
real=$(realpath -m -- "$d") || exit 22
[ "$real" = "$root/${d#./}" ] || [ "$d" = ./. ] || exit 22
[ "$(now)" = "$want" ] || exit 23
`
}

// Proxmox keeps /etc/pve in a database that fixes owners and permissions itself.
func onPVE(p string) bool { return strings.HasPrefix(p, "etc/pve/") }

// Write replaces one file with the content of in, in a single step: until the new
// content is complete and verified the old file stays in place. expect is the
// checksum of the present file, or "missing". dirs are the folders that hold it,
// outermost first; it returns those it had to create.
func (r Restorer) Write(e archive.Entry, dirs []archive.Entry, expect string, in io.Reader) ([]string, error) {
	var b strings.Builder
	b.WriteString("umask 077\n" + r.begin(e.Path, expect))
	for _, d := range dirs {
		q := Quote("./" + d.Path)
		b.WriteString("[ -d " + q + " ] || { mkdir -- " + q + " && echo " + Quote("DIR "+d.Path))
		if !onPVE(d.Path + "/") {
			fmt.Fprintf(&b, " && chown %d:%d -- %s && chmod %o -- %s", d.UID, d.GID, q, d.Mode&0o7777, q)
		}
		b.WriteString("; } || exit 21\n")
	}
	// Names that the programs reading these folders ignore.
	tmp := `t=$(mktemp -- "$d/.${p##*/}.proxstash-XXXXXX") || exit 24`
	if onPVE(e.Path) {
		tmp = `t="$p.tmp.$$"`
	}
	b.WriteString(tmp + `
trap 'rm -f -- "$t"' EXIT
trap 'exit 1' HUP INT TERM PIPE
cat > "$t" || exit 24
[ "$(sha256sum < "$t" | cut -c1-64)" = ` + Quote(e.SHA256) + ` ] || exit 25
`)
	if !onPVE(e.Path) {
		fmt.Fprintf(&b, "chown %d:%d -- \"$t\" && chmod %o -- \"$t\" || exit 24\n", e.UID, e.GID, e.Mode&0o777)
	}
	b.WriteString(`sync -- "$t" 2>/dev/null
[ "$(now)" = "$want" ] || exit 23
mv -fT -- "$t" "$p" || exit 26
[ "$(now)" = ` + Quote(e.SHA256) + ` ] || exit 27
`)
	var out bytes.Buffer
	err := r.Run.Pipe(b.String(), in, &out)
	var made []string
	for _, l := range strings.Split(out.String(), "\n") {
		if d, ok := strings.CutPrefix(l, "DIR "); ok {
			made = append(made, d)
		}
	}
	return made, explainWrite(err)
}

// Remove deletes a file that a restore had created, and the folders made for it
// if they are empty again.
func (r Restorer) Remove(p, expect string, made []string) error {
	s := r.begin(p, expect) + "rm -f -- \"$p\" || exit 26\n"
	for i := len(made) - 1; i >= 0; i-- {
		s += "rmdir -- " + Quote("./"+made[i]) + " 2>/dev/null\n"
	}
	return explainWrite(r.Run.Pipe(s+"exit 0", strings.NewReader(""), io.Discard))
}
