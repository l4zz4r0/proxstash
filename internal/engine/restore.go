package engine

import (
	"archive/tar"
	"bufio"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"proxstash/internal/archive"
	"proxstash/internal/dest"
	"proxstash/internal/i18n"
	"proxstash/internal/model"
	"proxstash/internal/remote"
	"proxstash/internal/vault"
)

// Item is a file of a backup that differs from the one on the host.
type Item struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"` // changed, missing, attributes, other
	Size    int64  `json:"size"`
	Refused string `json:"refused,omitempty"` // why it cannot be restored from here
	Caution string `json:"caution,omitempty"`
}

// Plan is a backup compared with its host. Nothing has been written yet.
type Plan struct {
	ID       string   `json:"id"`
	HostID   string   `json:"hostId"`
	HostName string   `json:"hostName"`
	Warnings []string `json:"warnings"`
	Same     int      `json:"same"`
	Items    []Item   `json:"items"`

	made    time.Time
	destID  string
	path    string // of the archive
	pass    string
	entries map[string]archive.Entry
	states  map[string]remote.State
}

// task is what a waiting restore, or the undoing of one, has to do.
type task struct {
	plan  *Plan
	paths []string
	undo  string // the restore to undo
	pass  string
}

// Step records one file of a restore, so that it can be undone.
type Step struct {
	Path   string       `json:"path"`
	Before remote.State `json:"before"`
	SHA256 string       `json:"sha256"`         // of the restored content
	Made   []string     `json:"made,omitempty"` // folders created for it
	Tried  bool         `json:"tried"`          // it may have been written
}

type journal struct {
	HostID   string `json:"hostId"`
	Hostname string `json:"hostname"`
	Source   string `json:"source"` // archive the files came from
	Copy     string `json:"copy"`   // archive with the previous files, if any
	Steps    []Step `json:"steps"`
}

// ArchiveHost finds the host an archive was made from.
func ArchiveHost(c *model.Config, p string) *model.Host {
	d := strings.Split(p, "/")
	if j := c.Job(d[1][strings.LastIndexByte(d[1], '-')+1:]); j != nil {
		return c.Host(j.HostID)
	}
	var found *model.Host
	for i := range c.Hosts {
		if model.Slug(c.Hosts[i].Name) == d[0] {
			if found != nil {
				return nil // two hosts share the name: do not guess
			}
			found = &c.Hosts[i]
		}
	}
	return found
}

func major(v, product string) string {
	for _, p := range strings.Split(v, ", ") {
		if n, ok := strings.CutPrefix(p, product+" "); ok {
			m, _, _ := strings.Cut(n, ".")
			return m
		}
	}
	return ""
}

// look connects to a host and checks that it is the one the files came from.
func look(ctx context.Context, h *model.Host, hostname string) (*remote.Client, remote.Info, place, error) {
	c, err := remote.Dial(ctx, remote.HostTarget(h))
	if err != nil {
		return nil, remote.Info{}, place{}, err
	}
	in, err := c.Detect()
	if err == nil && !in.Root {
		err = i18n.New("root permissions are needed: use root or turn on sudo")
	}
	if err == nil && in.Hostname != hostname {
		err = i18n.Errorf("this backup comes from “%s”, but the host now calls itself “%s”: nothing can be restored there", hostname, in.Hostname)
	}
	at := place{PVE: in.Is("pve")}
	if err == nil {
		at.Cluster, at.Mounted, err = remote.Restorer{Run: c, Root: "/"}.Cluster()
	}
	if err != nil {
		c.Close()
		return nil, in, at, err
	}
	return c, in, at, nil
}

// MakePlan compares a configuration backup with its host.
func (e *Engine) MakePlan(ctx context.Context, h *model.Host, destID, p, pass string, m *archive.Manifest) (*Plan, error) {
	c, in, at, err := look(ctx, h, m.Host)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	pl := &Plan{ID: model.NewID(), HostID: h.ID, HostName: h.Name, Warnings: []string{}, Items: []Item{}, made: time.Now(),
		destID: destID, path: p, pass: pass, entries: map[string]archive.Entry{}}
	for _, k := range []string{"PVE", "PBS"} {
		if a, b := major(m.Version, k), major(in.Version, k); a != b && a != "" && b != "" {
			pl.Warnings = append(pl.Warnings, i18n.Sprintf("The backup was made with %s %s and the host now has %s: files may have a different format.", k, a, b))
		}
	}
	if at.Cluster {
		pl.Warnings = append(pl.Warnings, i18n.T("The host belongs to a cluster: the files in /etc/pve can only be compared."))
	}
	var paths []string
	for _, x := range m.Entries {
		if x.Type == "file" && x.SHA256 != "" && fs.ValidPath(x.Path) {
			paths = append(paths, x.Path)
		}
		if x.Type == "file" || x.Type == "dir" {
			pl.entries[x.Path] = x
		}
	}
	if pl.states, err = (remote.Restorer{Run: c, Root: "/"}).States(paths); err != nil {
		return nil, err
	}
	for _, p := range paths {
		x, s := pl.entries[p], pl.states[p]
		it := Item{Path: p, Size: x.Size, Refused: refuse(x, at), Caution: caution(p)}
		switch {
		case s.Kind == "missing":
			it.Kind = "missing"
		case s.Kind != "file":
			it.Kind = "other"
			if it.Refused == "" {
				it.Refused = i18n.T("on the host it is no longer an ordinary file")
			}
		case s.SHA256 != x.SHA256:
			it.Kind = "changed"
		case !strings.HasPrefix(p, "etc/pve/") && (s.Mode != x.Mode&0o7777 || s.UID != x.UID || s.GID != x.GID):
			it.Kind = "attributes"
		default:
			pl.Same++
			continue
		}
		pl.Items = append(pl.Items, it)
	}
	slices.SortFunc(pl.Items, func(a, b Item) int { return strings.Compare(a.Path, b.Path) })
	return pl, nil
}

// Archive returns where the plan's backup is.
func (p *Plan) Archive() (destID, name, pass string) { return p.destID, p.path, p.pass }

// Expired reports whether the comparison is too old to act on.
func (p *Plan) Expired() bool { return time.Since(p.made) > time.Hour }

// Restore queues the writing of the chosen files. Every choice is checked again
// here, whatever the window sent.
func (e *Engine) Restore(p *Plan, paths []string) (string, error) {
	if p.Expired() {
		return "", i18n.New("the comparison is no longer recent: open it again")
	}
	paths = slices.Clone(paths)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	if len(paths) == 0 {
		return "", i18n.New("choose at least one file")
	}
	for _, x := range paths {
		i := slices.IndexFunc(p.Items, func(it Item) bool { return it.Path == x })
		if i < 0 || p.Items[i].Refused != "" {
			return "", i18n.Errorf("/%s cannot be restored from here", x)
		}
	}
	return e.enqueueTask(p.HostID, "restore", i18n.T("Restore"), &task{plan: p, paths: paths})
}

// RestoreSource is the archive a restore took its files from.
func (e *Engine) RestoreSource(id string) string {
	if r, ok := e.Run(id); !ok || r.Kind != "restore" {
		return ""
	}
	j, _ := e.readJournal(id)
	return j.Source
}

// Undo queues the return to the files a restore had replaced.
func (e *Engine) Undo(id, pass string) (string, error) {
	r, ok := e.Run(id)
	if !ok || !r.CanUndo {
		return "", i18n.New("this restore can no longer be undone")
	}
	j, err := e.readJournal(id)
	if err != nil {
		return "", err
	}
	if j.Copy != "" {
		// Ask for a missing passphrase now rather than fail later.
		f, err := os.Open(filepath.Join(e.restoreDir(id), j.Copy))
		if err != nil {
			return "", err
		}
		defer f.Close()
		if _, err := archive.Decrypt(bufio.NewReader(f), j.Copy, pass); err != nil {
			return "", err
		}
	}
	return e.enqueueTask(j.HostID, "undo", i18n.T("Undo of a restore"), &task{undo: id, pass: pass})
}

func (e *Engine) enqueueTask(hostID, kind, name string, t *task) (string, error) {
	c, err := e.V.Get()
	if err != nil {
		return "", err
	}
	h := c.Host(hostID)
	if h == nil {
		return "", i18n.New("the host was deleted")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.st.Runs {
		if r.Kind != "" && r.HostID == hostID && (r.Status == model.StatusQueued || r.Status == model.StatusRunning) {
			return "", i18n.New("a restore is already in progress on this host")
		}
	}
	r := &model.Run{ID: model.NewID(), JobName: name, HostName: h.Name, Trigger: "manual", Start: time.Now(),
		Status: model.StatusQueued, Step: i18n.T("Waiting"), Kind: kind, HostID: hostID}
	e.st.Runs = append(e.st.Runs, r)
	e.pending = append(e.pending, r)
	e.loads[r.ID] = load{host: h.Address + ":" + strconv.Itoa(h.Port)}
	e.tasks[r.ID] = t
	e.saveLocked()
	e.poke()
	return r.ID, nil
}

func (e *Engine) restoreDir(id string) string { return filepath.Join(e.dir, "restores", id) }

func (e *Engine) readJournal(id string) (journal, error) {
	var j journal
	b, err := os.ReadFile(filepath.Join(e.restoreDir(id), "journal.json"))
	if err == nil {
		err = json.Unmarshal(b, &j)
	}
	if err != nil {
		return j, i18n.Errorf("the record of this restore cannot be read: %w", err)
	}
	return j, nil
}

func (e *Engine) writeJournal(id string, j *journal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return vault.WriteFile(filepath.Join(e.restoreDir(id), "journal.json"), b)
}

func (x *run) restore(t *task) error {
	conf, err := x.e.V.Get()
	if err != nil {
		return err
	}
	if x.host = conf.Host(x.r.HostID); x.host == nil {
		return i18n.New("the host was deleted")
	}
	if t.undo != "" {
		return x.undoFiles(t)
	}
	d := conf.Dest(t.plan.destID)
	if d == nil {
		return i18n.New("destination not found")
	}
	return x.restoreFiles(t, d)
}

func (x *run) restoreFiles(t *task, d *model.Dest) error {
	p := t.plan
	st, err := dest.Open(x.ctx, d)
	if err != nil {
		return err
	}
	defer st.Close()

	// Read the backup once in full before touching anything.
	x.step("Checking the backup")
	r, _, err := st.Open(x.ctx, p.path)
	if err != nil {
		return err
	}
	m, _, err := archive.ReadManifest(bufio.NewReaderSize(r, 1<<20), p.path, p.pass)
	r.Close()
	if err != nil {
		return err
	}
	x.step("Connecting to %s", x.host.Name)
	c, in, at, err := look(x.ctx, x.host, m.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	h := remote.Restorer{Run: c, Root: "/"}
	for _, n := range t.paths {
		if why := refuse(p.entries[n], at); why != "" {
			return i18n.Errorf("/%s cannot be restored from here", n)
		}
	}

	x.step("Saving the current files on this computer")
	j := &journal{HostID: x.host.ID, Hostname: in.Hostname, Source: p.path}
	if err := os.MkdirAll(x.e.restoreDir(x.r.ID), 0o700); err != nil {
		return err
	}
	x.e.dropOldRestores()
	defer func() {
		// Nothing was written: the copy of the current files serves no purpose.
		if !slices.ContainsFunc(j.Steps, func(s Step) bool { return s.Tried }) {
			_ = os.RemoveAll(x.e.restoreDir(x.r.ID))
		}
	}()
	var present []string
	for _, n := range t.paths {
		j.Steps = append(j.Steps, Step{Path: n, Before: p.states[n], SHA256: p.entries[n].SHA256})
		if p.states[n].Kind == "file" {
			present = append(present, n)
		}
	}
	if len(present) > 0 {
		if j.Copy, err = x.safetyCopy(h, in, p.pass, present, p.states); err != nil {
			return i18n.Errorf("the safety copy failed, so nothing was changed: %w", err)
		}
	}
	if err := x.e.writeJournal(x.r.ID, j); err != nil {
		return i18n.Errorf("the safety copy failed, so nothing was changed: %w", err)
	}
	x.log("info", "Current files saved on this computer: %d", len(present))

	// From here on files change: remember each one before touching it.
	r, _, err = st.Open(x.ctx, p.path)
	if err != nil {
		return err
	}
	defer r.Close()
	done := 0
	err = archive.Walk(bufio.NewReaderSize(r, 1<<20), p.path, p.pass, func(th *tar.Header, r io.Reader) error {
		i := slices.IndexFunc(j.Steps, func(s Step) bool { return "files/"+s.Path == th.Name })
		if i < 0 || j.Steps[i].Tried || th.Typeflag != tar.TypeReg {
			return nil
		}
		if x.ctx.Err() != nil {
			return x.ctx.Err()
		}
		s := &j.Steps[i]
		x.step("Writing /%s", s.Path)
		s.Tried = true
		if err := x.e.writeJournal(x.r.ID, j); err != nil {
			return err
		}
		x.e.mu.Lock()
		if !x.r.CanUndo {
			x.r.CanUndo = true
			x.e.saveLocked()
		}
		x.e.mu.Unlock()
		expect := s.Before.SHA256
		if s.Before.Kind == "missing" {
			expect = "missing"
		}
		made, err := h.Write(p.entries[s.Path], parents(p.entries, s.Path), expect, r)
		s.Made = made
		if e := x.e.writeJournal(x.r.ID, j); err == nil {
			err = e
		}
		if err != nil {
			return i18n.Errorf("/%s: %w", s.Path, err)
		}
		x.log("info", "Restored: /%s", s.Path)
		done++
		if done == len(j.Steps) {
			return io.EOF
		}
		return nil
	})
	if err == nil && done < len(j.Steps) {
		err = i18n.New("incomplete archive: some files are missing")
	}
	if err != nil {
		if x.ctx.Err() == nil {
			x.log("error", "Stopped after %d files of %d. The others were not touched.", done, len(j.Steps))
		}
		return err
	}
	var cmds []string
	for _, n := range t.paths {
		if c := after(n); c != "" && !slices.Contains(cmds, c) {
			cmds = append(cmds, c)
		}
	}
	if len(cmds) > 0 {
		x.log("info", "To make the changes effective, run on the host: %s", strings.Join(cmds, " ; "))
	}
	return nil
}

// parents lists the folders that hold a file, outermost first, as in the backup.
func parents(all map[string]archive.Entry, p string) []archive.Entry {
	var out []archive.Entry
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		e, ok := all[d]
		if !ok || e.Type != "dir" {
			e = archive.Entry{Path: d, Type: "dir", Mode: 0o755}
		}
		out = append(out, e)
	}
	slices.Reverse(out)
	return out
}

// safetyCopy downloads the files about to be replaced into an archive like any
// other, encrypted if the backup is, and reads it back.
func (x *run) safetyCopy(h remote.Restorer, in remote.Info, pass string, paths []string, want map[string]remote.State) (string, error) {
	name := archive.ConfigName(model.Slug(x.host.Name), time.Now(), pass != "")
	file := filepath.Join(x.e.restoreDir(x.r.ID), name)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	bw := bufio.NewWriterSize(f, 1<<20)
	a, err := archive.NewWriter(bw, pass, archive.Manifest{Host: in.Hostname, Address: x.host.Address, Roles: in.Roles, Version: in.Version, Created: time.Now()})
	if err != nil {
		return "", err
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(h.Tar(paths, pw)) }()
	if _, err = a.AddTar(pr, nil); err == nil {
		_, err = io.Copy(io.Discard, pr) // the exit status of tar
	}
	pr.CloseWithError(io.ErrClosedPipe)
	if err != nil {
		return "", err
	}
	got := map[string]string{}
	for _, e := range a.Manifest.Entries {
		got[e.Path] = e.SHA256
	}
	for _, p := range paths {
		if got[p] != want[p].SHA256 {
			return "", i18n.Errorf("/%s: %w", p, remote.ErrChanged)
		}
	}
	if err = a.Close(); err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		return "", err
	}
	r, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer r.Close()
	n, err := archive.Verify(bufio.NewReader(r), name, pass)
	if err == nil && n != len(paths) {
		err = i18n.New("incomplete archive: some files are missing")
	}
	return name, err
}

// dropOldRestores keeps the previous files of the latest restores only.
func (e *Engine) dropOldRestores() {
	const keep = 50
	l, _ := os.ReadDir(filepath.Join(e.dir, "restores"))
	if len(l) <= keep {
		return
	}
	when := func(d fs.DirEntry) time.Time {
		if i, err := d.Info(); err == nil {
			return i.ModTime()
		}
		return time.Time{}
	}
	slices.SortFunc(l, func(a, b fs.DirEntry) int { return when(b).Compare(when(a)) })
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range l[keep:] {
		if _, busy := e.cancels[d.Name()]; busy {
			continue
		}
		_ = os.RemoveAll(e.restoreDir(d.Name()))
		for _, r := range e.st.Runs {
			if r.ID == d.Name() {
				r.CanUndo = false
			}
		}
	}
}

func (x *run) undoFiles(t *task) error {
	j, err := x.e.readJournal(t.undo)
	if err != nil {
		return err
	}
	x.step("Connecting to %s", x.host.Name)
	c, _, _, err := look(x.ctx, x.host, j.Hostname)
	if err != nil {
		return err
	}
	defer c.Close()
	h := remote.Restorer{Run: c, Root: "/"}
	var paths []string
	for _, s := range j.Steps {
		if s.Tried {
			paths = append(paths, s.Path)
		}
	}
	now, err := h.States(paths)
	if err != nil {
		return err
	}
	todo := map[string]Step{}
	left := 0
	for _, s := range j.Steps {
		n := now[s.Path]
		switch {
		case !s.Tried || n == s.Before:
		case n.Kind == "file" && n.SHA256 == s.SHA256:
			todo[s.Path] = s
		default:
			x.log("warn", "/%s: %v", s.Path, remote.ErrChanged)
			left++
		}
	}
	done := 0
	if j.Copy != "" {
		f, err := os.Open(filepath.Join(x.e.restoreDir(t.undo), j.Copy))
		if err != nil {
			return err
		}
		defer f.Close()
		err = archive.Walk(bufio.NewReaderSize(f, 1<<20), j.Copy, t.pass, func(th *tar.Header, r io.Reader) error {
			s, ok := todo[strings.TrimPrefix(th.Name, "files/")]
			if !ok || s.Before.Kind != "file" || th.Typeflag != tar.TypeReg {
				return nil
			}
			if x.ctx.Err() != nil {
				return x.ctx.Err()
			}
			x.step("Writing /%s", s.Path)
			b := s.Before
			e := archive.Entry{Path: s.Path, Type: "file", Mode: b.Mode, UID: b.UID, GID: b.GID, SHA256: b.SHA256}
			if _, err := h.Write(e, nil, s.SHA256, r); err != nil {
				return i18n.Errorf("/%s: %w", s.Path, err)
			}
			delete(todo, s.Path)
			x.log("info", "Back as before: /%s", s.Path)
			done++
			return nil
		})
		if err != nil {
			return err
		}
	}
	// Folders were created by the first file that needed them: go backwards.
	for _, s := range slices.Backward(j.Steps) {
		if _, ok := todo[s.Path]; !ok || s.Before.Kind != "missing" {
			continue
		}
		if x.ctx.Err() != nil {
			return x.ctx.Err()
		}
		if err := h.Remove(s.Path, s.SHA256, s.Made); err != nil {
			return i18n.Errorf("/%s: %w", s.Path, err)
		}
		delete(todo, s.Path)
		x.log("info", "Removed, it did not exist before: /%s", s.Path)
		done++
	}
	if len(todo) > 0 {
		return i18n.New("incomplete archive: some files are missing")
	}
	if done == 0 && left == 0 {
		x.log("info", "Nothing to undo: the host already has the previous files")
	}
	var cmds []string
	for _, s := range j.Steps {
		if c := after(s.Path); s.Tried && c != "" && !slices.Contains(cmds, c) {
			cmds = append(cmds, c)
		}
	}
	if done > 0 && len(cmds) > 0 {
		x.log("info", "To make the changes effective, run on the host: %s", strings.Join(cmds, " ; "))
	}
	if left == 0 {
		x.e.mu.Lock()
		for _, r := range x.e.st.Runs {
			if r.ID == t.undo {
				r.CanUndo = false
			}
		}
		x.e.mu.Unlock()
	}
	return nil
}
