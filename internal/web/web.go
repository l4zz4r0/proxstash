// Package web serves the interface to a window on this computer only.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"proxstash/internal/archive"
	"proxstash/internal/desktop"
	"proxstash/internal/dest"
	"proxstash/internal/engine"
	"proxstash/internal/i18n"
	"proxstash/internal/model"
	"proxstash/internal/remote"
	"proxstash/internal/vault"
)

// Project is the home page of the program.
const Project = "https://github.com/l4zz4r0/proxstash"

//go:embed ui
var uiFS embed.FS

type Server struct {
	V       *vault.Vault
	E       *engine.Engine
	Version string
	Quit    func()
	Addr    string // host:port the window uses
	Secret  string // lets a second launch of the program ask for a window

	session string
	mu      sync.Mutex
	tickets map[string]time.Time
	windows int       // interface pages currently open
	seen    bool      // whether one was ever open
	idle    time.Time // when the last one closed
	closing chan struct{}
	plans   map[string]*engine.Plan // comparisons shown in the window
}

func token() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func New(v *vault.Vault, e *engine.Engine, addr, version string, quit func()) *Server {
	return &Server{V: v, E: e, Addr: addr, Version: version, Quit: quit, Secret: token(), session: token(), tickets: map[string]time.Time{}, plans: map[string]*engine.Plan{},
		idle: time.Now(), closing: make(chan struct{})}
}

// Close ends the long-lived requests of open windows.
func (s *Server) Close() { close(s.closing) }

// Closed reports whether the person has closed the window: none is open, none is
// about to open, and enough time has passed for this not to be a page reload.
func (s *Server) Closed(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, exp := range s.tickets {
		if now.Before(exp) {
			return false
		}
	}
	return s.seen && s.windows == 0 && now.Sub(s.idle) > 3*time.Second
}

// alive is a request that lasts as long as its window.
func (s *Server) alive(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.windows++
	s.seen = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.windows--
		s.idle = time.Now()
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		if _, err := io.WriteString(w, ":\n\n"); err != nil {
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.closing:
			return
		case <-t.C:
		}
	}
}

// LaunchURL returns an address that opens the interface once. Command lines are
// visible to other users of the computer, so it must not be reusable.
func (s *Server) LaunchURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := token()
	s.tickets[t] = time.Now().Add(2 * time.Minute)
	return "http://" + s.Addr + "/enter?t=" + t
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Server) cookie() string {
	return "proxstash_" + s.Addr[strings.LastIndexByte(s.Addr, ':')+1:]
}

type apiFunc func(ctx context.Context, body []byte) (any, error)

func (s *Server) Handler() http.Handler {
	sub, _ := fs.Sub(uiFS, "ui")
	files := http.FileServerFS(sub)
	api := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		// Refuse other names for this address (DNS rebinding).
		if r.Host != s.Addr {
			http.Error(w, i18n.T("address not allowed"), http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/enter":
			s.mu.Lock()
			exp, ok := s.tickets[r.URL.Query().Get("t")]
			delete(s.tickets, r.URL.Query().Get("t"))
			s.mu.Unlock()
			if !ok || time.Now().After(exp) {
				http.Error(w, i18n.T("This link was already used. Open ProxStash from the applications menu."), http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: s.cookie(), Value: s.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		case "/window":
			if r.Method != "POST" || !same(r.Header.Get("X-Secret"), s.Secret) {
				http.Error(w, i18n.T("not allowed"), http.StatusForbidden)
				return
			}
			io.WriteString(w, s.LaunchURL())
			return
		}
		if c, err := r.Cookie(s.cookie()); err != nil || !same(c.Value, s.session) {
			http.Error(w, i18n.T("Invalid session. Open ProxStash from the applications menu."), http.StatusForbidden)
			return
		}
		if r.URL.Path == "/alive" {
			s.alive(w, r)
			return
		}
		if r.URL.Path == "/lang.js" {
			b, _ := json.Marshal(i18n.Messages)
			h.Set("Content-Type", "text/javascript; charset=utf-8")
			fmt.Fprintf(w, "const LANG = %q, MESSAGES = %s;\n", i18n.Lang, b)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			files.ServeHTTP(w, r)
			return
		}
		// The custom header cannot be sent by another site without our consent.
		if r.Method != "POST" || r.Header.Get("X-ProxStash") != "1" {
			http.Error(w, i18n.T("request not allowed"), http.StatusForbidden)
			return
		}
		f := api[strings.TrimPrefix(r.URL.Path, "/api/")]
		if f == nil {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, i18n.T("request too large"), http.StatusRequestEntityTooLarge)
			return
		}
		out, err := f(r.Context(), body)
		h.Set("Content-Type", "application/json")
		if err != nil {
			res := map[string]any{"error": err.Error()}
			var u *remote.UnknownHostKey
			switch {
			case errors.As(err, &u):
				res["hostKey"], res["fingerprint"], res["keyType"], res["known"] = u.Key, u.Fingerprint, u.Type, u.Known
			case errors.Is(err, archive.ErrPassphrase):
				res["passphrase"] = true
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			out = res
		}
		if out == nil {
			out = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
}

func on[T any](f func(context.Context, T) (any, error)) apiFunc {
	return func(ctx context.Context, b []byte) (any, error) {
		var v T
		if len(bytes.TrimSpace(b)) > 0 {
			if err := json.Unmarshal(b, &v); err != nil {
				return nil, i18n.Errorf("invalid request: %w", err)
			}
		}
		return f(ctx, v)
	}
}

type idReq struct {
	ID string `json:"id"`
}

type archReq struct {
	DestID   string   `json:"destId"`
	Path     string   `json:"path"`
	Other    string   `json:"other"`
	Pass     string   `json:"pass"`
	Member   string   `json:"member"`
	Dir      string   `json:"dir"`
	Prefixes []string `json:"prefixes"`
}

func (s *Server) routes() map[string]apiFunc {
	return map[string]apiFunc{
		"state":         on(s.state),
		"vault/protect": on(s.protect),
		"vault/unlock": on(func(_ context.Context, q struct {
			Password string `json:"password"`
		}) (any, error) {
			return nil, s.V.Unlock(q.Password)
		}),
		"host/test":      on(s.hostTest),
		"host/save":      on(s.hostSave),
		"host/delete":    on(s.hostDelete),
		"host/guests":    on(s.hostGuests),
		"dest/save":      on(s.destSave),
		"dest/delete":    on(s.destDelete),
		"job/save":       on(s.jobSave),
		"job/delete":     on(s.jobDelete),
		"job/clone":      on(s.jobClone),
		"job/passphrase": on(s.jobPassphrase),
		"job/run": on(func(_ context.Context, q idReq) (any, error) {
			id, err := s.E.Enqueue(q.ID, "manual")
			return map[string]string{"id": id}, err
		}),
		"run": on(func(_ context.Context, q idReq) (any, error) {
			r, ok := s.E.Run(q.ID)
			if !ok {
				return nil, i18n.New("run not found")
			}
			return r, nil
		}),
		"run/cancel": on(func(_ context.Context, q idReq) (any, error) { s.E.Cancel(q.ID); return nil, nil }),
		"archives":   on(s.archives),
		"archive/open": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			m, inv, err := s.manifest(ctx, st, q, q.Path)
			if err != nil {
				return nil, err
			}
			return map[string]any{"manifest": m, "inventory": inv}, nil
		}),
		"archive/file": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			b, err := s.member(ctx, st, q, q.Path)
			if err != nil {
				return nil, err
			}
			if !archive.IsText(b) {
				return map[string]any{"binary": true, "size": len(b)}, nil
			}
			return map[string]any{"text": string(b)}, nil
		}),
		"archive/verify": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			m, err := engine.VerifyArchive(ctx, st, q.Path, s.pass(q, q.Path))
			return map[string]string{"message": m}, err
		}),
		"archive/copy": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			d, err := absDir(q.Dir)
			if err != nil {
				return nil, err
			}
			p, err := engine.SaveCopy(ctx, st, q.Path, s.pass(q, q.Path), d)
			return map[string]string{"path": p}, err
		}),
		"archive/extract": s.arch(s.extract),
		"archive/delete": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			if err := st.Delete(ctx, q.Path); err != nil {
				return nil, err
			}
			return nil, st.Delete(ctx, q.Path+".sha256")
		}),
		"archive/compare": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			a, _, err := s.manifest(ctx, st, q, q.Other)
			if err != nil {
				return nil, err
			}
			b, _, err := s.manifest(ctx, st, q, q.Path)
			if err != nil {
				return nil, err
			}
			return map[string]any{"changes": archive.Compare(a, b)}, nil
		}),
		"archive/diff": s.arch(func(ctx context.Context, st dest.Store, q archReq) (any, error) {
			a, err := s.member(ctx, st, q, q.Other)
			if err != nil {
				return nil, err
			}
			b, err := s.member(ctx, st, q, q.Path)
			if err != nil {
				return nil, err
			}
			if !archive.IsText(a) || !archive.IsText(b) {
				return map[string]any{"binary": true}, nil
			}
			d, ok := archive.Diff(a, b)
			if !ok {
				return map[string]any{"tooBig": true}, nil
			}
			return map[string]any{"lines": d}, nil
		}),
		"restore/plan":  s.arch(s.restorePlan),
		"restore/diff":  on(s.restoreDiff),
		"restore/apply": on(s.restoreApply),
		"restore/undo": on(func(_ context.Context, q struct {
			ID   string `json:"id"`
			Pass string `json:"pass"`
		}) (any, error) {
			if p := s.E.RestoreSource(q.ID); p != "" {
				q.Pass = s.pass(archReq{Pass: q.Pass}, p)
			}
			id, err := s.E.Undo(q.ID, q.Pass)
			return map[string]string{"id": id}, err
		}),
		"fs":    on(s.browse),
		"mkdir": on(s.mkdir),
		"app/autostart": on(func(_ context.Context, q struct {
			On bool `json:"on"`
		}) (any, error) {
			return nil, desktop.SetAutostart(q.On)
		}),
		"app/install": on(func(context.Context, struct{}) (any, error) { return nil, desktop.Install() }),
		"app/project": on(func(context.Context, struct{}) (any, error) { return nil, desktop.OpenURL(Project) }),
		"app/quit": on(func(context.Context, struct{}) (any, error) {
			time.AfterFunc(300*time.Millisecond, s.Quit)
			return nil, nil
		}),
	}
}

type hostOut struct {
	model.Host
	HasPassword bool   `json:"hasPassword"`
	HasKeyPass  bool   `json:"hasKeyPass"`
	Fingerprint string `json:"fingerprint"`
}
type destOut struct {
	model.Dest
	HasPassword bool   `json:"hasPassword"`
	HasKeyPass  bool   `json:"hasKeyPass"`
	HasSecret   bool   `json:"hasSecret"`
	Fingerprint string `json:"fingerprint"`
}
type jobOut struct {
	model.Job
	HasPassphrase bool      `json:"hasPassphrase"`
	Next          time.Time `json:"next"`
}

// state is everything the window shows, without any secret.
func (s *Server) state(context.Context, struct{}) (any, error) {
	home, _ := os.UserHomeDir()
	out := map[string]any{"vault": s.V.State(), "protection": s.V.Mode(), "version": s.Version, "os": runtime.GOOS, "home": home,
		"agent": os.Getenv("SSH_AUTH_SOCK") != "", "autostart": desktop.Autostart(), "installed": desktop.Installed(), "canInstall": desktop.CanInstall}
	c, err := s.V.Get()
	if err != nil {
		return out, nil
	}
	hosts, dests, jobs := []hostOut{}, []destOut{}, []jobOut{}
	for _, h := range c.Hosts {
		o := hostOut{Host: h, HasPassword: h.Password != "", HasKeyPass: h.KeyPassphrase != "", Fingerprint: remote.Fingerprint(h.HostKey)}
		o.Password, o.KeyPassphrase = "", ""
		hosts = append(hosts, o)
	}
	for _, d := range c.Dests {
		o := destOut{Dest: d, HasPassword: d.Password != "", HasKeyPass: d.KeyPassphrase != "", HasSecret: d.SecretKey != "", Fingerprint: remote.Fingerprint(d.HostKey)}
		o.Password, o.KeyPassphrase, o.SecretKey = "", "", ""
		dests = append(dests, o)
	}
	for _, j := range c.Jobs {
		o := jobOut{Job: j, HasPassphrase: j.Passphrase != ""}
		o.Passphrase = ""
		if j.Enabled {
			o.Next = engine.NextDue(j.Schedule, time.Now())
		}
		jobs = append(jobs, o)
	}
	runs := s.E.Runs()
	if len(runs) > 400 {
		runs = runs[:400]
	}
	out["hosts"], out["dests"], out["jobs"], out["runs"] = hosts, dests, jobs, runs
	return out, nil
}

func (s *Server) protect(_ context.Context, q struct {
	Password string `json:"password"`
}) (any, error) {
	if q.Password != "" && len([]rune(q.Password)) < 8 {
		return nil, i18n.New("the master password must have at least 8 characters")
	}
	return nil, s.V.Protect(q.Password)
}

// fillHost completes a form with the stored secrets it left blank.
func (s *Server) fillHost(h *model.Host) error {
	h.Name, h.Address, h.User = strings.TrimSpace(h.Name), strings.TrimSpace(h.Address), strings.TrimSpace(h.User)
	if h.Name == "" || h.Address == "" {
		return i18n.New("a name and an address are needed")
	}
	if h.User == "" {
		h.User = "root"
	}
	if h.Port < 1 || h.Port > 65535 {
		h.Port = 22
	}
	c, err := s.V.Get()
	if err != nil {
		return err
	}
	if o := c.Host(h.ID); o != nil {
		// Never send a stored secret to an address it was not entered for.
		if o.Address == h.Address && o.Port == h.Port {
			if h.Password == "" {
				h.Password = o.Password
			}
			if h.KeyPassphrase == "" && h.KeyPath == o.KeyPath {
				h.KeyPassphrase = o.KeyPassphrase
			}
		}
	}
	return nil
}

func (s *Server) hostTest(ctx context.Context, h model.Host) (any, error) {
	if err := s.fillHost(&h); err != nil {
		return nil, err
	}
	in, _, err := probeHost(ctx, &h)
	return in, err
}

func probeHost(ctx context.Context, h *model.Host) (remote.Info, *remote.Client, error) {
	c, err := remote.Dial(ctx, remote.HostTarget(h))
	if err != nil {
		return remote.Info{}, nil, err
	}
	defer c.Close()
	in, err := c.Detect()
	if err == nil && !in.Root {
		err = i18n.New("connected, but root permissions are needed: use root or turn on sudo")
	}
	return in, c, err
}

func (s *Server) hostSave(ctx context.Context, h model.Host) (any, error) {
	if err := s.fillHost(&h); err != nil {
		return nil, err
	}
	if h.HostKey == "" {
		return nil, i18n.New("check the connection first")
	}
	in, _, err := probeHost(ctx, &h)
	if err != nil {
		return nil, err
	}
	h.Roles, h.Version = in.Roles, in.Version
	err = s.V.Update(func(c *model.Config) error {
		if o := c.Host(h.ID); o != nil {
			*o = h
			return nil
		}
		h.ID = model.NewID()
		c.Hosts = append(c.Hosts, h)
		return nil
	})
	return h.ID, err
}

func (s *Server) hostDelete(_ context.Context, q idReq) (any, error) {
	return nil, s.V.Update(func(c *model.Config) error {
		for _, j := range c.Jobs {
			if j.HostID == q.ID {
				return i18n.Errorf("the host is used by the backup “%s”: delete that first", j.Name)
			}
		}
		for i := range c.Hosts {
			if c.Hosts[i].ID == q.ID {
				c.Hosts = append(c.Hosts[:i], c.Hosts[i+1:]...)
				return nil
			}
		}
		return i18n.New("host not found")
	})
}

func (s *Server) hostGuests(ctx context.Context, q idReq) (any, error) {
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	h := c.Host(q.ID)
	if h == nil {
		return nil, i18n.New("host not found")
	}
	cl, err := remote.Dial(ctx, remote.HostTarget(h))
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	g, err := cl.Guests()
	if err != nil {
		return nil, err
	}
	sort.Slice(g, func(i, j int) bool { return g[i].ID < g[j].ID })
	return map[string]any{"guests": g}, nil
}

func (s *Server) destSave(ctx context.Context, d model.Dest) (any, error) {
	d.Name, d.Address, d.User = strings.TrimSpace(d.Name), strings.TrimSpace(d.Address), strings.TrimSpace(d.User)
	d.Path = strings.TrimSpace(d.Path)
	if d.Name == "" {
		return nil, i18n.New("give the destination a name")
	}
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	if d.Port < 1 || d.Port > 65535 {
		d.Port = 22
		if d.Type == "smb" {
			d.Port = 445
		}
	}
	if d.Type == "smb" {
		if err := dest.NormalizeSMB(&d); err != nil {
			return nil, err
		}
	}
	if o := c.Dest(d.ID); o != nil && o.Type == d.Type {
		if o.Address == d.Address && o.Port == d.Port {
			if d.Password == "" {
				d.Password = o.Password
			}
			if d.KeyPassphrase == "" && d.KeyPath == o.KeyPath {
				d.KeyPassphrase = o.KeyPassphrase
			}
		}
		if d.SecretKey == "" && o.Endpoint == d.Endpoint {
			d.SecretKey = o.SecretKey
		}
	}
	if d.Type == "folder" {
		d.Path = remote.Expand(d.Path)
	}
	st, err := dest.Open(ctx, &d)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	if err := st.Check(ctx, true); err != nil {
		return nil, err
	}
	return nil, s.V.Update(func(c *model.Config) error {
		if o := c.Dest(d.ID); o != nil {
			*o = d
			return nil
		}
		d.ID = model.NewID()
		c.Dests = append(c.Dests, d)
		return nil
	})
}

func (s *Server) destDelete(_ context.Context, q idReq) (any, error) {
	return nil, s.V.Update(func(c *model.Config) error {
		for _, j := range c.Jobs {
			for _, id := range j.DestIDs {
				if id == q.ID {
					return i18n.Errorf("the destination is used by the backup “%s”: remove it from there first", j.Name)
				}
			}
		}
		for i := range c.Dests {
			if c.Dests[i].ID == q.ID {
				c.Dests = append(c.Dests[:i], c.Dests[i+1:]...)
				return nil
			}
		}
		return i18n.New("destination not found")
	})
}

func (s *Server) jobSave(_ context.Context, j model.Job) (any, error) {
	j.Name = strings.TrimSpace(j.Name)
	if j.Name == "" {
		return nil, i18n.New("give the backup a name")
	}
	if !j.Config && !j.AllGuests && len(j.Guests) == 0 {
		return nil, i18n.New("choose what to save: the configuration, the virtual machines or both")
	}
	if len(j.DestIDs) == 0 {
		return nil, i18n.New("choose at least one destination")
	}
	if j.GuestMode != "stop" {
		j.GuestMode = "snapshot"
	}
	return nil, s.V.Update(func(c *model.Config) error {
		h := c.Host(j.HostID)
		if h == nil {
			return i18n.New("choose a host")
		}
		for _, id := range j.DestIDs {
			if c.Dest(id) == nil {
				return i18n.New("one of the destinations no longer exists")
			}
		}
		o := c.Job(j.ID)
		if o != nil && j.Passphrase == "" {
			j.Passphrase = o.Passphrase
		}
		if j.Encrypt && len([]rune(j.Passphrase)) < 10 {
			return i18n.New("the encryption passphrase must have at least 10 characters")
		}
		j.Since = time.Now()
		if o != nil {
			if o.Schedule == j.Schedule && o.Enabled == j.Enabled {
				j.Since = o.Since
			}
			*o = j
			return nil
		}
		j.ID = model.NewID()
		c.Jobs = append(c.Jobs, j)
		return nil
	})
}

// jobClone creates for another host a backup with the same settings, passphrase
// included. Guests belong to one host, so only the configuration is copied.
func (s *Server) jobClone(_ context.Context, q struct {
	From   string `json:"from"`
	HostID string `json:"hostId"`
}) (any, error) {
	return nil, s.V.Update(func(c *model.Config) error {
		o, h := c.Job(q.From), c.Host(q.HostID)
		if o == nil || h == nil {
			return i18n.New("backup or host not found")
		}
		if !o.Config {
			return i18n.New("the backup to copy does not include the host configuration")
		}
		j := *o
		j.ID, j.Name, j.HostID, j.Since = model.NewID(), h.Name, h.ID, time.Now()
		j.AllGuests, j.Guests = false, []int{}
		j.ExtraPaths, j.Excludes, j.DestIDs = slices.Clone(o.ExtraPaths), slices.Clone(o.Excludes), slices.Clone(o.DestIDs)
		c.Jobs = append(c.Jobs, j)
		return nil
	})
}

func (s *Server) jobDelete(_ context.Context, q idReq) (any, error) {
	return nil, s.V.Update(func(c *model.Config) error {
		for i := range c.Jobs {
			if c.Jobs[i].ID == q.ID {
				c.Jobs = append(c.Jobs[:i], c.Jobs[i+1:]...)
				return nil
			}
		}
		return i18n.New("backup not found")
	})
}

func (s *Server) jobPassphrase(_ context.Context, q idReq) (any, error) {
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	j := c.Job(q.ID)
	if j == nil || j.Passphrase == "" {
		return nil, i18n.New("this backup has no passphrase")
	}
	return map[string]string{"passphrase": j.Passphrase}, nil
}

func (s *Server) open(ctx context.Context, id string) (dest.Store, error) {
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	d := c.Dest(id)
	if d == nil {
		return nil, i18n.New("destination not found")
	}
	return dest.Open(ctx, d)
}

func (s *Server) archives(ctx context.Context, q archReq) (any, error) {
	st, err := s.open(ctx, q.DestID)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	l, err := engine.ListArchives(ctx, st)
	if err != nil {
		return nil, err
	}
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	engine.NameHosts(l, &c)
	return map[string]any{"archives": l}, nil
}

// arch validates an archive request and opens its destination.
func (s *Server) arch(f func(context.Context, dest.Store, archReq) (any, error)) apiFunc {
	return on(func(ctx context.Context, q archReq) (any, error) {
		if err := engine.CheckPath(q.Path); err != nil {
			return nil, err
		}
		if q.Other != "" {
			if err := engine.CheckPath(q.Other); err != nil {
				return nil, err
			}
		}
		st, err := s.open(ctx, q.DestID)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		return f(ctx, st, q)
	})
}

// pass picks the passphrase typed by the user or the one of the job that made it.
func (s *Server) pass(q archReq, p string) string {
	if q.Pass != "" || !strings.HasSuffix(p, ".age") {
		return q.Pass
	}
	if c, err := s.V.Get(); err == nil {
		d := strings.Split(p, "/")[1]
		if j := c.Job(d[strings.LastIndexByte(d, '-')+1:]); j != nil {
			return j.Passphrase
		}
	}
	return ""
}

func (s *Server) manifest(ctx context.Context, st dest.Store, q archReq, p string) (*archive.Manifest, map[string]int64, error) {
	if n, _ := archive.ParseName(filepath.Base(p)); n.Kind != "config" {
		return nil, nil, i18n.New("only configuration backups can be browsed")
	}
	r, _, err := st.Open(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	return archive.ReadManifest(r, p, s.pass(q, p))
}

type capped struct {
	bytes.Buffer
}

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > 4<<20 {
		return 0, i18n.New("file too large to preview: extract it to a folder")
	}
	return c.Buffer.Write(p)
}

func (s *Server) member(ctx context.Context, st dest.Store, q archReq, p string) ([]byte, error) {
	r, _, err := st.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var b capped
	err = archive.ReadMember(r, p, s.pass(q, p), q.Member, &b)
	return b.Bytes(), err
}

// restorePlan compares a backup with the host it came from.
func (s *Server) restorePlan(ctx context.Context, st dest.Store, q archReq) (any, error) {
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	h := engine.ArchiveHost(&c, q.Path)
	if h == nil {
		return nil, i18n.New("the host of this backup is no longer in the list: add it again with the same name")
	}
	m, _, err := s.manifest(ctx, st, q, q.Path)
	if err != nil {
		return nil, err
	}
	p, err := s.E.MakePlan(ctx, h, q.DestID, q.Path, s.pass(q, q.Path), m)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, o := range s.plans {
		if o.Expired() {
			delete(s.plans, id)
		}
	}
	s.plans[p.ID] = p
	return p, nil
}

func (s *Server) plan(id string) (*engine.Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.plans[id]; p != nil && !p.Expired() {
		return p, nil
	}
	return nil, i18n.New("the comparison is no longer recent: open it again")
}

// restoreDiff shows what putting a file back would change.
func (s *Server) restoreDiff(ctx context.Context, q struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}) (any, error) {
	p, err := s.plan(q.ID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(p.Items, func(it engine.Item) bool { return it.Path == q.Path })
	if i < 0 {
		return nil, i18n.New("file not present in the archive")
	}
	c, err := s.V.Get()
	if err != nil {
		return nil, err
	}
	h := c.Host(p.HostID)
	if h == nil {
		return nil, i18n.New("host not found")
	}
	destID, name, pass := p.Archive()
	st, err := s.open(ctx, destID)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	b, err := s.member(ctx, st, archReq{Pass: pass, Member: "files/" + q.Path}, name)
	if err != nil {
		return nil, err
	}
	var a capped
	if k := p.Items[i].Kind; k == "changed" || k == "attributes" {
		cl, err := remote.Dial(ctx, remote.HostTarget(h))
		if err != nil {
			return nil, err
		}
		defer cl.Close()
		if err := (remote.Restorer{Run: cl, Root: "/"}).Read(q.Path, &a); err != nil {
			return nil, err
		}
	}
	if !archive.IsText(a.Bytes()) || !archive.IsText(b) {
		return map[string]any{"binary": true}, nil
	}
	d, ok := archive.Diff(a.Bytes(), b)
	if !ok {
		return map[string]any{"tooBig": true}, nil
	}
	return map[string]any{"lines": d}, nil
}

func (s *Server) restoreApply(_ context.Context, q struct {
	ID      string   `json:"id"`
	Paths   []string `json:"paths"`
	Confirm string   `json:"confirm"`
}) (any, error) {
	p, err := s.plan(q.ID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(q.Confirm) != p.HostName {
		return nil, i18n.New("the name written is not that of the host")
	}
	id, err := s.E.Restore(p, q.Paths)
	if err == nil {
		s.mu.Lock()
		delete(s.plans, q.ID)
		s.mu.Unlock()
	}
	return map[string]string{"id": id}, err
}

func absDir(d string) (string, error) {
	d = remote.Expand(strings.TrimSpace(d))
	if !filepath.IsAbs(d) {
		return "", i18n.New("choose a folder")
	}
	return filepath.Clean(d), nil
}

func (s *Server) extract(ctx context.Context, st dest.Store, q archReq) (any, error) {
	d, err := absDir(q.Dir)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(q.Path)
	base = base[:strings.Index(base, ".")]
	out := filepath.Join(d, base)
	for i := 2; ; i++ {
		if _, err := os.Lstat(out); errors.Is(err, fs.ErrNotExist) {
			break
		}
		out = filepath.Join(d, fmt.Sprintf("%s-%d", base, i))
	}
	r, _, err := st.Open(ctx, q.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	n, skipped, err := archive.Extract(r, q.Path, s.pass(q, q.Path), out, q.Prefixes)
	if err != nil {
		_ = os.Remove(out) // only if nothing was written
		return nil, err
	}
	return map[string]any{"path": out, "files": n, "skipped": skipped}, nil
}

func (s *Server) browse(_ context.Context, q struct {
	Path  string `json:"path"`
	Files bool   `json:"files"`
}) (any, error) {
	p := remote.Expand(q.Path)
	if p == "" {
		p, _ = os.UserHomeDir()
	}
	for {
		if i, err := os.Stat(p); err == nil && i.IsDir() {
			break
		}
		up := filepath.Dir(p)
		if up == p {
			break
		}
		p = up
	}
	l, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	dirs, files := []string{}, []string{}
	for _, e := range l {
		i, err := os.Stat(filepath.Join(p, e.Name()))
		if err != nil {
			continue
		}
		if i.IsDir() {
			dirs = append(dirs, e.Name())
		} else if q.Files && i.Mode().IsRegular() {
			files = append(files, e.Name())
		}
	}
	parent := filepath.Dir(p)
	if parent == p {
		parent = ""
	}
	return map[string]any{"path": p, "parent": parent, "dirs": dirs, "files": files, "sep": string(filepath.Separator), "roots": desktop.Roots()}, nil
}

func (s *Server) mkdir(_ context.Context, q struct {
	Path string `json:"path"`
	Name string `json:"name"`
}) (any, error) {
	if q.Name == "" || q.Name != filepath.Base(q.Name) || q.Name == ".." || q.Name == "." {
		return nil, i18n.New("invalid folder name")
	}
	p := filepath.Join(q.Path, q.Name)
	return map[string]string{"path": p}, os.Mkdir(p, 0o755)
}
