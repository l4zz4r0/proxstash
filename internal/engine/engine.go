// Package engine runs backup jobs, now or on schedule, a few at a time.
package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"proxstash/internal/archive"
	"proxstash/internal/dest"
	"proxstash/internal/i18n"
	"proxstash/internal/model"
	"proxstash/internal/remote"
	"proxstash/internal/vault"
)

type persisted struct {
	Runs      []*model.Run         `json:"runs"`
	LastSched map[string]time.Time `json:"lastSched"`
}

type Engine struct {
	V      *vault.Vault
	dir    string
	Notify func(title, text string)

	mu      sync.Mutex
	st      persisted
	pending []*model.Run
	cancels map[string]context.CancelFunc // running
	loads   map[string]load               // waiting or running
	tasks   map[string]*task              // restores waiting or running
	wake    chan struct{}
	ctx     context.Context
	stop    context.CancelFunc
	wg      sync.WaitGroup
}

func New(dir string, v *vault.Vault) *Engine {
	ctx, stop := context.WithCancel(context.Background())
	e := &Engine{V: v, dir: dir, cancels: map[string]context.CancelFunc{}, loads: map[string]load{}, tasks: map[string]*task{}, wake: make(chan struct{}, 1), ctx: ctx, stop: stop}
	if b, err := os.ReadFile(e.path()); err == nil {
		if err := json.Unmarshal(b, &e.st); err != nil {
			log.Printf("unreadable history, starting a new one: %v", err)
			_ = os.Rename(e.path(), e.path()+".damaged")
			e.st = persisted{}
		}
	}
	if e.st.LastSched == nil {
		e.st.LastSched = map[string]time.Time{}
	}
	for _, r := range e.st.Runs {
		if r.Status == model.StatusRunning || r.Status == model.StatusQueued {
			r.Status, r.End, r.Step = model.StatusError, time.Now(), ""
			r.Log = append(r.Log, model.LogLine{Time: r.End, Level: "error", Text: closedText(r)})
		}
	}
	return e
}

func (e *Engine) path() string { return filepath.Join(e.dir, "history.json") }

// Start launches the dispatcher and the scheduler.
func (e *Engine) Start() {
	e.wg.Add(2)
	go e.dispatcher()
	go e.scheduler()
}

// Shutdown cancels the current runs and waits for their clean-up.
func (e *Engine) Shutdown() { e.stop(); e.wg.Wait() }

func (e *Engine) saveLocked() {
	if len(e.st.Runs) > 1000 {
		e.st.Runs = append([]*model.Run(nil), e.st.Runs[len(e.st.Runs)-1000:]...)
	}
	b, err := json.Marshal(e.st)
	if err == nil {
		err = vault.WriteFile(e.path(), b)
	}
	if err != nil {
		log.Printf("history not saved: %v", err)
	}
}

func copyRun(r *model.Run, withLog bool) model.Run {
	c := *r
	c.Artifacts = append([]model.Artifact{}, r.Artifacts...)
	c.Log = nil
	if withLog {
		c.Log = append([]model.LogLine{}, r.Log...)
	}
	return c
}

// Runs lists runs, newest first, without logs.
func (e *Engine) Runs() []model.Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]model.Run, 0, len(e.st.Runs))
	for i := len(e.st.Runs) - 1; i >= 0; i-- {
		out = append(out, copyRun(e.st.Runs[i], false))
	}
	return out
}

func (e *Engine) Run(id string) (model.Run, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.st.Runs {
		if r.ID == id {
			return copyRun(r, true), true
		}
	}
	return model.Run{}, false
}

func (e *Engine) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.pending)+len(e.cancels) > 0
}

// Enqueue asks for a job to run. A job already waiting or running is not added twice.
func (e *Engine) Enqueue(jobID, trigger string) (string, error) {
	c, err := e.V.Get()
	if err != nil {
		return "", err
	}
	j := c.Job(jobID)
	if j == nil {
		return "", i18n.New("backup not found")
	}
	h := c.Host(j.HostID)
	if h == nil {
		return "", i18n.New("the host of this backup no longer exists")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.st.Runs {
		if r.JobID == jobID && (r.Status == model.StatusQueued || r.Status == model.StatusRunning) {
			return r.ID, nil
		}
	}
	r := &model.Run{ID: model.NewID(), JobID: j.ID, JobName: j.Name, HostName: h.Name, Trigger: trigger,
		Start: time.Now(), Status: model.StatusQueued, Step: i18n.T("Waiting")}
	e.st.Runs = append(e.st.Runs, r)
	e.pending = append(e.pending, r)
	e.loads[r.ID] = load{host: h.Address + ":" + strconv.Itoa(h.Port), guests: j.AllGuests || len(j.Guests) > 0}
	if trigger == "schedule" {
		e.st.LastSched[jobID] = time.Now()
	}
	e.saveLocked()
	e.poke()
	return r.ID, nil
}

func (e *Engine) Cancel(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.cancels[id]; c != nil {
		c()
		return
	}
	for i, r := range e.pending {
		if r.ID == id {
			e.pending = slices.Delete(e.pending, i, i+1)
			delete(e.loads, id)
			delete(e.tasks, id)
			r.Status, r.End, r.Step = model.StatusCancelled, time.Now(), ""
			e.saveLocked()
			return
		}
	}
}

func (e *Engine) scheduler() {
	defer e.wg.Done()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		e.schedule(time.Now())
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// schedule starts what is due. A time missed because the computer was off is
// recovered once, at the first opportunity.
func (e *Engine) schedule(now time.Time) {
	c, err := e.V.Get()
	if err != nil {
		return // locked
	}
	for _, j := range c.Jobs {
		if !j.Enabled {
			continue
		}
		due := PrevDue(j.Schedule, now)
		e.mu.Lock()
		last := e.st.LastSched[j.ID]
		e.mu.Unlock()
		if due.IsZero() || !due.After(j.Since) || !due.After(last) {
			continue
		}
		if _, err := e.Enqueue(j.ID, "schedule"); err != nil {
			log.Printf("scheduling %s: %v", j.Name, err)
		}
	}
}

// maxParallel is how many backups run together. Most of a configuration backup is
// spent waiting for the host, so a few at a time cost nothing.
const maxParallel = 5

// load is what a queued run will occupy.
type load struct {
	host   string
	guests bool
}

// next picks the first waiting run that may start now: one backup at a time per
// host, and one at a time among those copying whole guests, which can fill the
// network and the disks on their own.
func next(pending []*model.Run, loads map[string]load, running map[string]context.CancelFunc) int {
	if len(running) >= maxParallel {
		return -1
	}
	hosts, guests := map[string]bool{}, false
	for id := range running {
		hosts[loads[id].host] = true
		guests = guests || loads[id].guests
	}
	return slices.IndexFunc(pending, func(r *model.Run) bool {
		l := loads[r.ID]
		return !hosts[l.host] && !(l.guests && guests)
	})
}

// dispatcher starts waiting runs as soon as there is room for them.
func (e *Engine) dispatcher() {
	defer e.wg.Done()
	for {
		e.mu.Lock()
		for e.ctx.Err() == nil {
			i := next(e.pending, e.loads, e.cancels)
			if i < 0 {
				break
			}
			r := e.pending[i]
			e.pending = slices.Delete(e.pending, i, i+1)
			ctx, cancel := context.WithCancel(e.ctx)
			e.cancels[r.ID] = cancel
			r.Status, r.Start = model.StatusRunning, time.Now()
			e.saveLocked()
			e.wg.Add(1)
			go e.execute(ctx, cancel, r)
		}
		e.mu.Unlock()
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
		}
	}
}

func (e *Engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) execute(ctx context.Context, cancel context.CancelFunc, r *model.Run) {
	defer e.wg.Done()
	defer cancel()
	x := &run{e: e, r: r, ctx: ctx}
	e.mu.Lock()
	t := e.tasks[r.ID]
	e.mu.Unlock()
	var err error
	if t != nil {
		err = x.restore(t)
	} else {
		err = x.do()
	}

	e.mu.Lock()
	delete(e.tasks, r.ID)
	delete(e.cancels, r.ID)
	delete(e.loads, r.ID)
	r.End, r.Step = time.Now(), ""
	switch {
	case ctx.Err() != nil:
		r.Status = model.StatusCancelled
		x.logLocked("warn", cancelledText(r))
	case err != nil:
		r.Status = model.StatusError
		x.logLocked("error", err.Error())
	case x.failed:
		r.Status = model.StatusError
	case x.warned:
		r.Status = model.StatusWarning
	default:
		r.Status = model.StatusOK
	}
	status, name, host := r.Status, r.JobName, r.HostName
	e.saveLocked()
	e.mu.Unlock()
	e.poke()
	if t == nil && e.Notify != nil && (status == model.StatusError || status == model.StatusWarning) {
		msg := i18n.T("Backup completed with warnings")
		if status == model.StatusError {
			msg = i18n.T("Backup failed")
		}
		e.Notify(msg, name+" ("+host+")")
	}
}

func closedText(r *model.Run) string {
	if r.Kind != "" {
		return i18n.T("The program was closed during the restore: some files may already be in place")
	}
	return i18n.T("The program was closed during the backup")
}

func cancelledText(r *model.Run) string {
	if r.Kind != "" {
		return i18n.T("Stopped: the files already written stay in place")
	}
	return i18n.T("Backup cancelled")
}

type target struct {
	d *model.Dest
	s dest.Store
}

type run struct {
	e              *Engine
	r              *model.Run
	ctx            context.Context
	failed, warned bool

	job     *model.Job
	host    *model.Host
	client  *remote.Client
	info    remote.Info
	targets []target
	staging string
	home    *dest.Folder // the destination that shares its disk with staging
	written map[string][]string
}

func (x *run) logLocked(level, text string) {
	x.r.Log = append(x.r.Log, model.LogLine{Time: time.Now(), Level: level, Text: text})
}
func (x *run) log(level, format string, a ...any) {
	x.e.mu.Lock()
	defer x.e.mu.Unlock()
	switch level {
	case "warn":
		x.warned = true
	case "error":
		x.failed = true
	}
	x.logLocked(level, i18n.Sprintf(format, a...))
}
func (x *run) step(format string, a ...any) {
	x.e.mu.Lock()
	defer x.e.mu.Unlock()
	x.r.Step, x.r.Bytes = i18n.Sprintf(format, a...), 0
}
func (x *run) progress(n int64) {
	x.e.mu.Lock()
	x.r.Bytes += n
	x.e.mu.Unlock()
}

func (x *run) connect() error {
	x.step("Connecting to %s", x.host.Name)
	for try := 0; ; try++ {
		c, err := remote.Dial(x.ctx, remote.HostTarget(x.host))
		if err == nil {
			x.client = c
			return nil
		}
		// After resuming from sleep the network may need a moment.
		var unknown *remote.UnknownHostKey
		var changed *remote.ChangedHostKey
		var auth *remote.AuthError
		if x.r.Trigger != "schedule" || try >= 3 || errors.As(err, &unknown) || errors.As(err, &changed) ||
			errors.As(err, &auth) {
			return err
		}
		x.e.mu.Lock()
		x.logLocked("info", i18n.Sprintf("%s. Trying again in a minute", err.Error()))
		x.e.mu.Unlock()
		select {
		case <-x.ctx.Done():
			return x.ctx.Err()
		case <-time.After(time.Minute):
		}
	}
}

func (x *run) do() error {
	conf, err := x.e.V.Get()
	if err != nil {
		return err
	}
	x.job = conf.Job(x.r.JobID)
	if x.job == nil {
		return i18n.New("the backup was deleted")
	}
	if x.host = conf.Host(x.job.HostID); x.host == nil {
		return i18n.New("the host was deleted")
	}
	x.written = map[string][]string{}

	x.step("Opening the destinations")
	defer func() {
		for _, t := range x.targets {
			t.s.Close()
		}
	}()
	for _, id := range x.job.DestIDs {
		d := conf.Dest(id)
		if d == nil {
			x.log("error", "A destination of this backup no longer exists")
			continue
		}
		s, err := dest.Open(x.ctx, d)
		if err == nil {
			err = s.Check(x.ctx, false)
			if err != nil {
				s.Close()
			}
		}
		if err != nil {
			x.log("error", "Destination %s not available: %v", d.Name, err)
			continue
		}
		x.targets = append(x.targets, target{d, s})
	}
	if len(x.targets) == 0 {
		return i18n.New("no destination available")
	}
	for _, t := range x.targets {
		if f, ok := t.s.(*dest.Folder); ok {
			if d, err := f.Staging(); err == nil {
				x.home, x.staging = f, d
				break
			}
		}
	}
	if x.staging == "" {
		x.staging = remote.Expand(conf.WorkDir)
		if x.staging == "" {
			x.staging = filepath.Join(x.e.dir, "incoming")
		}
		if err := os.MkdirAll(x.staging, 0o700); err != nil {
			return err
		}
	}
	x.sweep()

	if err := x.connect(); err != nil {
		return err
	}
	defer func() { x.client.Close() }()
	if x.info, err = x.client.Detect(); err != nil {
		return i18n.Errorf("the host does not answer commands: %w", err)
	}
	if !x.info.Root {
		return i18n.New("root permissions are needed: use the root user, or turn on sudo in the host settings")
	}
	if len(x.info.Roles) == 0 {
		x.log("warn", "Neither Proxmox VE nor Proxmox Backup Server found on this host: saving only the system configuration")
	} else {
		x.log("info", "Connected to %s (%s)", x.info.Hostname, x.info.Version)
	}

	if x.job.Config {
		if err := x.config(); err != nil {
			if x.ctx.Err() != nil {
				return x.ctx.Err()
			}
			x.log("error", "Configuration not saved: %v", err)
		}
	}
	if x.job.AllGuests || len(x.job.Guests) > 0 {
		if err := x.guests(); err != nil {
			if x.ctx.Err() != nil {
				return x.ctx.Err()
			}
			x.log("error", "%v", err)
		}
	}
	x.prune()
	return x.ctx.Err()
}

// sweep removes scratch files abandoned by a crash. Other computers may share
// the folder, so only old ones go.
func (x *run) sweep() {
	l, _ := os.ReadDir(x.staging)
	for _, d := range l {
		if i, err := d.Info(); err == nil && i.Mode().IsRegular() && strings.HasPrefix(d.Name(), "ps-") && time.Since(i.ModTime()) > 7*24*time.Hour {
			os.Remove(filepath.Join(x.staging, d.Name()))
		}
	}
}

// store produces an archive in the staging folder with fill, then delivers it.
func (x *run) store(name string, fill func(io.Writer) error) error {
	tmp := filepath.Join(x.staging, "ps-"+x.r.ID+"-"+name)
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 1<<20)
	m := archive.NewMeter(bw, x.progress)
	err = fill(m)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	art := model.Artifact{Name: name, Size: m.N, SHA256: m.Sum()}
	sumFile := tmp + ".sha256"
	defer os.Remove(sumFile)
	if err := os.WriteFile(sumFile, []byte(art.SHA256+"  "+name+"\n"), 0o600); err != nil {
		return err
	}
	dir := model.JobDir(x.host, x.job) + "/"
	deliver := func(t target, last bool) {
		x.step("Copying %s to %s", name, t.d.Name)
		var err error
		if last {
			err = x.home.Adopt(tmp, dir+name)
		} else {
			err = t.s.Put(x.ctx, dir+name, tmp, x.progress)
		}
		if err == nil {
			err = t.s.Put(x.ctx, dir+name+".sha256", sumFile, nil)
		}
		if x.ctx.Err() != nil {
			return
		}
		if err != nil {
			x.log("error", "Copy of %s to %s failed: %v", name, t.d.Name, err)
			return
		}
		art.Dests = append(art.Dests, t.d.ID)
		n, _ := archive.ParseName(name)
		x.written[t.d.ID] = append(x.written[t.d.ID], n.Group())
	}
	// The destination that owns the staging folder goes last: it takes the file.
	for _, t := range x.targets {
		if t.s != dest.Store(x.home) {
			deliver(t, false)
		}
	}
	if x.home != nil {
		for _, t := range x.targets {
			if t.s == dest.Store(x.home) {
				deliver(t, true)
			}
		}
	}
	if x.ctx.Err() != nil {
		return x.ctx.Err()
	}
	if len(art.Dests) == 0 {
		return i18n.Errorf("no destination received %s", name)
	}
	x.e.mu.Lock()
	x.r.Artifacts = append(x.r.Artifacts, art)
	x.e.mu.Unlock()
	return nil
}

func (x *run) pass() string {
	if x.job.Encrypt {
		return x.job.Passphrase
	}
	return ""
}

func (x *run) config() error {
	now := time.Now()
	files := 0
	var warns []string
	name := archive.ConfigName(model.Slug(x.host.Name), now, x.job.Encrypt)
	err := x.store(name, func(w io.Writer) error {
		a, err := archive.NewWriter(w, x.pass(), archive.Manifest{Host: x.info.Hostname, Address: x.host.Address,
			Roles: x.info.Roles, Version: x.info.Version, Created: now})
		if err != nil {
			return err
		}
		cephSilent := false
		for _, i := range remote.Inventory(x.info) {
			if cephSilent && strings.HasPrefix(i.Name, "ceph-") && i.Name != "ceph-disks.txt" {
				continue
			}
			if x.ctx.Err() != nil {
				return x.ctx.Err()
			}
			x.step("Collecting the inventory: %s", strings.TrimSuffix(i.Name, filepath.Ext(i.Name)))
			b, err := x.client.RunInventory(i)
			var ee *remote.ExitError
			if errors.As(err, &ee) {
				warns = append(warns, i18n.Sprintf("Inventory %s not available", i.Name))
				continue
			}
			if err != nil {
				return err
			}
			if bytes.HasPrefix(b, []byte(remote.CephSilent)) {
				if !cephSilent {
					warns = append(warns, i18n.T("Ceph does not answer: its layout and user keys are missing"))
				}
				cephSilent = true
				continue
			}
			if i.Name == remote.CephKeys && !bytes.Contains(b, []byte("[client.admin]")) {
				warns = append(warns, i18n.T("The Ceph user keys were not exported"))
				continue
			}
			if err := a.AddBytes("inventory/"+i.Name, b); err != nil {
				return err
			}
		}
		x.step("Downloading the configuration files")
		changed := false
		script := remote.ConfigScript(remote.ConfigPaths(x.job.RootHome, x.job.ExtraPaths), x.job.Excludes)
		err = x.client.Stream("sh", script, func(l string) {
			switch {
			case l == "PROXSTASH-CHANGED":
				changed = true
			case strings.Contains(l, "file changed as we read it"), strings.Contains(l, "socket ignored"),
				strings.Contains(l, "Removing leading"), l == "":
			default:
				if len(warns) < 50 {
					warns = append(warns, l)
				}
			}
		}, func(r io.Reader) error {
			n, err := a.AddTar(r, nil)
			files = n
			return err
		})
		if err != nil {
			return err
		}
		if files == 0 {
			return i18n.New("the host sent no files")
		}
		if x.info.Is("pve") && !a.Has("etc/pve/") {
			warns = append(warns, i18n.T("/etc/pve is empty: the pve-cluster service is stopped, so VMs, storage and users are missing"))
		}
		if x.info.Is("pbs") && !a.Has("etc/proxmox-backup/") {
			warns = append(warns, i18n.T("/etc/proxmox-backup is empty or not readable"))
		}
		_ = changed // a file rewritten while being read is normal on a live host
		a.Manifest.Warnings = append(a.Manifest.Warnings, warns...)
		return a.Close()
	})
	if err != nil {
		return err
	}
	for _, w := range warns {
		x.log("warn", "%s", w)
	}
	x.log("info", "Configuration saved: %d files", files)
	return nil
}

func (x *run) guests() error {
	if !x.info.Is("pve") {
		return i18n.New("virtual machines can only be saved from a Proxmox VE host")
	}
	all, err := x.client.Guests()
	if err != nil {
		return err
	}
	var todo []remote.Guest
	for _, g := range all {
		if x.job.AllGuests || slices.Contains(x.job.Guests, g.ID) {
			todo = append(todo, g)
		}
	}
	if !x.job.AllGuests {
		for _, id := range x.job.Guests {
			if !slices.ContainsFunc(all, func(g remote.Guest) bool { return g.ID == id }) {
				x.log("error", "Guest %d is not on this node: deleted or migrated?", id)
			}
		}
	}
	for i, g := range todo {
		if x.ctx.Err() != nil {
			return x.ctx.Err()
		}
		name := archive.GuestName(g.Type, g.ID, time.Now(), x.job.Encrypt)
		err := x.store(name, func(w io.Writer) error {
			x.step("Saving %d %s (%d of %d)", g.ID, g.Name, i+1, len(todo))
			enc, err := archive.Encrypt(w, x.pass())
			if err != nil {
				return err
			}
			var failure, cause string
			err = x.client.Stream("bash", remote.GuestScript(g.ID, x.job.GuestMode), func(l string) {
				if strings.HasPrefix(l, "ERROR:") && failure == "" {
					failure = explain(l, cause)
				}
				if c := strings.TrimSpace(strings.TrimPrefix(l, "INFO:")); strings.HasPrefix(c, "tar: ") && !strings.Contains(c, "exiting now") {
					cause = c
				}
			}, func(r io.Reader) error {
				br := bufio.NewReaderSize(r, 1<<20)
				h, err := br.Peek(4)
				if err != nil && err != io.EOF {
					return err
				}
				if len(h) == 4 && !bytes.Equal(h, zstdMagic) {
					return i18n.New("vzdump sent data in an unexpected format")
				}
				n, err := io.Copy(enc, br)
				if err == nil && n < 4 {
					// Let vzdump's own exit status explain an empty stream.
					failure = i18n.T("vzdump sent no data")
				}
				return err
			})
			if failure != "" {
				return errors.New(failure)
			}
			if err != nil {
				return err
			}
			return enc.Close()
		})
		if x.ctx.Err() != nil {
			return x.ctx.Err()
		}
		if err != nil {
			x.log("error", "%s %d %s not saved: %v", kindName(g.Type), g.ID, g.Name, err)
			continue
		}
		x.log("info", "%s %d %s saved", kindName(g.Type), g.ID, g.Name)
	}
	return nil
}

var reCommand = regexp.MustCompile(`command '.*' failed: `)

// explain shortens a vzdump error, which can quote a very long command, and adds
// the message of the program that actually failed.
func explain(line, cause string) string {
	s := strings.TrimSpace(strings.TrimPrefix(line, "ERROR:"))
	s = reCommand.ReplaceAllString(s, i18n.T("vzdump internal command failed: "))
	if cause != "" {
		s += " (" + cause + ")"
	}
	return s
}

var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

func kindName(t string) string {
	if t == "lxc" {
		return "Container"
	}
	return "VM"
}

// prune applies retention, only to series that received a new archive in this
// run: a failing backup must never consume the good copies.
func (x *run) prune() {
	if x.job.Keep.Zero() {
		return
	}
	for _, t := range x.targets {
		groups := x.written[t.d.ID]
		if len(groups) == 0 || x.ctx.Err() != nil {
			continue
		}
		x.step("Deleting expired backups on %s", t.d.Name)
		items, err := ListArchives(x.ctx, t.s)
		if err != nil {
			x.log("warn", "Clean-up on %s failed: %v", t.d.Name, err)
			continue
		}
		n := 0
		for _, g := range groups {
			var set []Archive
			var times []time.Time
			for _, it := range items {
				if it.JobID == x.job.ID && it.Group() == g {
					set = append(set, it)
					times = append(times, it.Time)
				}
			}
			for _, i := range Prune(times, x.job.Keep) {
				err := t.s.Delete(x.ctx, set[i].Path)
				if err == nil {
					err = t.s.Delete(x.ctx, set[i].Path+".sha256")
				}
				if err != nil {
					x.log("warn", "Cannot delete %s: %v", set[i].Path, err)
					break
				}
				n++
			}
		}
		if n > 0 {
			x.log("info", "Expired backups deleted on %s: %d", t.d.Name, n)
		}
	}
}
