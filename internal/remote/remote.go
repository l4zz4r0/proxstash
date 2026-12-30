// Package remote talks to Proxmox hosts over SSH, using only programs that are
// already part of Proxmox VE and Proxmox Backup Server.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

// Target is what is needed to open an SSH connection.
type Target struct {
	Address, User, Auth, Password, KeyPath, KeyPassphrase, HostKey string
	Port                                                           int
	Sudo                                                           bool
}

func HostTarget(h *model.Host) Target {
	return Target{Address: h.Address, User: h.User, Auth: h.Auth, Password: h.Password, KeyPath: h.KeyPath,
		KeyPassphrase: h.KeyPassphrase, HostKey: h.HostKey, Port: h.Port, Sudo: h.Sudo}
}

func DestTarget(d *model.Dest) Target {
	return Target{Address: d.Address, User: d.User, Auth: d.Auth, Password: d.Password, KeyPath: d.KeyPath,
		KeyPassphrase: d.KeyPassphrase, HostKey: d.HostKey, Port: d.Port}
}

// UnknownHostKey means the server has not been approved by the user yet.
type UnknownHostKey struct {
	Key, Fingerprint, Type string
	Known                  string // what known_hosts says: KnownYes, KnownChanged or empty
}

func (e *UnknownHostKey) Error() string {
	return i18n.Sprintf("the server's identity has not been confirmed yet (%s)", e.Fingerprint)
}

// ChangedHostKey means the server does not match the approved identity.
type ChangedHostKey struct{ Fingerprint string }

func (e *ChangedHostKey) Error() string {
	return i18n.Sprintf("the server's identity has changed (now %s). If you did not reinstall the host, someone could be intercepting the connection. To accept it, press “Edit”, then “Forget” next to the identity, and check again", e.Fingerprint)
}

// AuthError means the server refused the credentials.
type AuthError struct{ User string }

func (e *AuthError) Error() string {
	return i18n.Sprintf("access denied for user %q: check password or key", e.User)
}

type Client struct {
	c    *ssh.Client
	sudo bool
	done chan struct{}
	once sync.Once
}

func Expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}

func authMethods(t Target) ([]ssh.AuthMethod, func(), error) {
	nop := func() {}
	switch t.Auth {
	case "key":
		b, err := os.ReadFile(Expand(t.KeyPath))
		if err != nil {
			return nil, nop, i18n.Errorf("the SSH key cannot be read: %w", err)
		}
		var s ssh.Signer
		if t.KeyPassphrase != "" {
			s, err = ssh.ParsePrivateKeyWithPassphrase(b, []byte(t.KeyPassphrase))
		} else {
			s, err = ssh.ParsePrivateKey(b)
		}
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, nop, i18n.New("the SSH key is protected: enter its passphrase")
		}
		if err != nil {
			return nil, nop, i18n.Errorf("invalid SSH key or wrong passphrase: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(s)}, nop, nil
	case "agent":
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, nop, i18n.New("no SSH agent running (SSH_AUTH_SOCK not set)")
		}
		conn, err := net.Dial("unix", sock)
		if err != nil {
			return nil, nop, i18n.Errorf("the SSH agent cannot be reached: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(conn).Signers)}, func() { conn.Close() }, nil
	default:
		pw := t.Password
		return []ssh.AuthMethod{ssh.Password(pw), ssh.KeyboardInteractive(
			func(_, _ string, q []string, echo []bool) ([]string, error) {
				a := make([]string, len(q))
				for i := range q {
					if !echo[i] {
						a[i] = pw
					}
				}
				return a, nil
			})}, nop, nil
	}
}

func algorithmsFor(key ssh.PublicKey) []string {
	if key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{key.Type()}
}

// Dial connects and authenticates. Cancelling ctx closes the connection.
func Dial(ctx context.Context, t Target) (*Client, error) {
	if t.Port == 0 {
		t.Port = 22
	}
	// The callback error is wrapped as text by the ssh package, so keep it here.
	var keyErr error
	cfg := &ssh.ClientConfig{User: t.User, Timeout: 15 * time.Second}
	// On first contact prefer the key type OpenSSH prefers, so that it can be
	// compared with the one the user already approved in known_hosts.
	cfg.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	var pinned ssh.PublicKey
	if t.HostKey != "" {
		k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.HostKey))
		if err != nil {
			return nil, i18n.New("the saved server identity is not valid")
		}
		pinned = k
		cfg.HostKeyAlgorithms = algorithmsFor(k)
	}
	cfg.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if pinned == nil {
			keyErr = &UnknownHostKey{Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))),
				Fingerprint: ssh.FingerprintSHA256(k), Type: k.Type(), Known: lookup(knownFiles(), t.Address, t.Port, k)}
			return keyErr
		}
		if !bytes.Equal(pinned.Marshal(), k.Marshal()) {
			keyErr = &ChangedHostKey{ssh.FingerprintSHA256(k)}
			return keyErr
		}
		return nil
	}
	auth, closeAuth, err := authMethods(t)
	if err != nil {
		return nil, err
	}
	defer closeAuth()
	cfg.Auth = auth

	addr := net.JoinHostPort(strings.Trim(t.Address, "[]"), strconv.Itoa(t.Port))
	conn, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, i18n.Errorf("%s cannot be reached: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		stop()
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if keyErr != nil {
			return nil, keyErr
		}
		// 51 is SSH_MSG_USERAUTH_FAILURE, surfaced raw by some servers.
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "unexpected message type 51") {
			return nil, &AuthError{t.User}
		}
		if strings.Contains(err.Error(), "no common algorithm for host key") {
			return nil, i18n.New("the server no longer offers the approved key type. If you reinstalled it, press “Edit”, then “Forget” next to the identity, and check again")
		}
		return nil, i18n.Errorf("SSH connection failed: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	cl := &Client{c: ssh.NewClient(sc, chans, reqs), sudo: t.Sudo, done: make(chan struct{})}
	go cl.keepalive()
	go func() { <-cl.done; stop() }()
	return cl, nil
}

func (c *Client) SSH() *ssh.Client { return c.c }

func (c *Client) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.c.Close()
}

// keepalive drops a connection whose peer has vanished, so a run cannot hang forever.
func (c *Client) keepalive() {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
		}
		ok := make(chan error, 1)
		go func() { _, _, err := c.c.SendRequest("keepalive@openssh.com", true, nil); ok <- err }()
		select {
		case <-c.done:
			return
		case err := <-ok:
			if err == nil {
				continue
			}
		case <-time.After(60 * time.Second):
		}
		c.c.Close()
		return
	}
}

// Quote makes s a single POSIX shell word.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (c *Client) wrap(shell, script string) string {
	cmd := shell + " -c " + Quote("export LC_ALL=C PATH=/usr/sbin:/usr/bin:/sbin:/bin:/usr/local/sbin:/usr/local/bin\n"+script)
	if c.sudo {
		cmd = "sudo -n " + cmd
	}
	return cmd
}

// tail keeps the end of a program's error output.
type tail struct {
	mu   sync.Mutex
	b    []byte
	line func(string)
	part []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 16384 {
		t.b = append([]byte(nil), t.b[len(t.b)-8192:]...)
	}
	if t.line != nil {
		t.part = append(t.part, p...)
		for {
			i := bytes.IndexByte(t.part, '\n')
			if i < 0 {
				break
			}
			t.line(strings.TrimSpace(string(t.part[:i])))
			t.part = t.part[i+1:]
		}
		if len(t.part) > 8192 {
			t.part = nil
		}
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

// ExitError reports a remote command that finished with a non-zero status.
type ExitError struct {
	Status int
	Stderr string
}

func (e *ExitError) Error() string {
	s := e.Stderr
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	}
	if s == "" {
		s = i18n.T("no details")
	}
	return i18n.Sprintf("remote command ended with code %d: %s", e.Status, s)
}

// Stream runs a script and hands its standard output to consume. It succeeds
// only if consume read everything and the script exited with status 0.
func (c *Client) Stream(shell, script string, onStderr func(string), consume func(io.Reader) error) error {
	s, err := c.c.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	out, err := s.StdoutPipe()
	if err != nil {
		return err
	}
	se := &tail{line: onStderr}
	s.Stderr = se
	if err := s.Start(c.wrap(shell, script)); err != nil {
		return err
	}
	cerr := consume(out)
	if cerr != nil {
		_ = s.Signal(ssh.SIGTERM)
		s.Close()
		return cerr
	}
	if _, err := io.Copy(io.Discard, out); err != nil {
		return err
	}
	err = s.Wait()
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return &ExitError{ee.ExitStatus(), se.String()}
	}
	if err != nil {
		return i18n.Errorf("connection lost: %w", err)
	}
	return nil
}

// Output runs a script and returns at most 32 MiB of output.
func (c *Client) Output(script string) ([]byte, error) {
	var b bytes.Buffer
	err := c.Stream("sh", script, nil, func(r io.Reader) error {
		n, err := io.Copy(&b, io.LimitReader(r, 32<<20+1))
		if n > 32<<20 {
			return i18n.New("answer too large")
		}
		return err
	})
	return b.Bytes(), err
}

type Info struct {
	Hostname string   `json:"hostname"`
	Roles    []string `json:"roles"`
	Version  string   `json:"version"`
	Root     bool     `json:"root"`
	Ceph     bool     `json:"ceph"`
}

func (i Info) Is(role string) bool {
	for _, r := range i.Roles {
		if r == role {
			return true
		}
	}
	return false
}

func (c *Client) Detect() (Info, error) {
	out, err := c.Output(`echo "host $(hostname)"; echo "uid $(id -u)"
if command -v pveversion >/dev/null 2>&1; then echo "pve $(pveversion 2>/dev/null | head -n1)"; fi
if command -v proxmox-backup-manager >/dev/null 2>&1; then echo "pbs $(proxmox-backup-manager version 2>/dev/null | head -n1)"; fi
if command -v ceph >/dev/null 2>&1 && [ -e /etc/ceph/ceph.conf ]; then echo "ceph 1"; fi`)
	if err != nil {
		if c.sudo {
			return Info{}, i18n.Errorf("passwordless sudo is not available for this user: %w", err)
		}
		return Info{}, err
	}
	in := Info{Roles: []string{}}
	var vers []string
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "host":
			in.Hostname = v
		case "uid":
			in.Root = v == "0"
		case "ceph":
			in.Ceph = true
		case "pve":
			in.Roles = append(in.Roles, "pve")
			if p := strings.Split(v, "/"); len(p) > 1 {
				vers = append(vers, "PVE "+p[1])
			}
		case "pbs":
			in.Roles = append(in.Roles, "pbs")
			if f := strings.Fields(v); len(f) > 1 {
				vers = append(vers, "PBS "+f[1])
			}
		}
	}
	in.Version = strings.Join(vers, ", ")
	return in, nil
}

type Guest struct {
	ID     int    `json:"id"`
	Type   string `json:"type"` // qemu, lxc
	Name   string `json:"name"`
	Status string `json:"status"`
	Disk   int64  `json:"disk"`
}

func (c *Client) Guests() ([]Guest, error) {
	var all []Guest
	for _, typ := range []string{"qemu", "lxc"} {
		out, err := c.Output("pvesh get /nodes/localhost/" + typ + " --output-format json")
		if err != nil {
			return nil, i18n.Errorf("%s list not available: %w", typ, err)
		}
		var raw []struct {
			VMID    json.RawMessage `json:"vmid"` // number or string depending on version
			Name    string          `json:"name"`
			Status  string          `json:"status"`
			MaxDisk float64         `json:"maxdisk"`
		}
		if err := json.Unmarshal(out, &raw); err != nil {
			return nil, i18n.Errorf("%s list not understood: %w", typ, err)
		}
		for _, g := range raw {
			id, err := strconv.Atoi(strings.Trim(string(g.VMID), `"`))
			if err != nil {
				return nil, i18n.Errorf("invalid VMID: %s", g.VMID)
			}
			all = append(all, Guest{ID: id, Type: typ, Name: g.Name, Status: g.Status, Disk: int64(g.MaxDisk)})
		}
	}
	return all, nil
}

// GuestScript streams one guest to standard output. vzdump keeps its log and
// scratch files in a folder that is removed when it finishes. The folder must be
// traversable: for unprivileged containers vzdump runs tar as a mapped user, not
// as root. Its random name still cannot be listed by others.
func GuestScript(id int, mode string) string {
	if mode != "stop" {
		mode = "snapshot"
	}
	return fmt.Sprintf(`umask 022
d=$(mktemp -d /var/tmp/proxstash.XXXXXX) || exit 1
trap 'rm -rf "$d"' EXIT
chmod 711 "$d" || exit 1
trap 'exit 143' HUP INT TERM PIPE
vzdump %d --stdout 1 --compress zstd --mode %s --remove 0 --dumpdir "$d"`, id, mode)
}

// CephSilent is the output of an inventory command when the monitors do not answer.
const CephSilent = "CEPH-SILENT"

// CephKeys holds every Ceph user with its key, in the format of "ceph auth import".
const CephKeys = "ceph-users.keyring"

type InventoryCmd struct{ Name, Cmd string }

// Inventory lists read-only commands describing the host.
func Inventory(in Info) []InventoryCmd {
	l := []InventoryCmd{
		{"system.txt", "uname -a; cat /etc/os-release; uptime"},
		{"packages.txt", "dpkg-query -W -f='${binary:Package}\\t${Version}\\t${db:Status-Status}\\n'"},
		{"packages-manual.txt", "apt-mark showmanual"},
		{"network.txt", "ip -d address; echo; ip route show table all; echo; ip -6 route"},
		{"disks.txt", "lsblk -o NAME,SIZE,TYPE,FSTYPE,MOUNTPOINT,UUID,PARTUUID,MODEL,SERIAL; echo; blkid; echo; df -hT"},
		{"partitions.txt", "for d in $(lsblk -dnpo NAME,TYPE | awk '$2==\"disk\"{print $1}'); do echo \"# $d\"; sfdisk -d \"$d\"; done"},
		{"lvm.txt", "command -v pvs && { pvs; vgs; lvs -a; }"},
		{"zfs.txt", "command -v zpool && { zpool status -P; zpool list -v; zfs list -o name,used,avail,refer,mountpoint; zpool get all; }"},
		{"hardware.txt", "lspci -nnk; echo; lsusb; echo; lscpu; echo; free -h"},
		{"services.txt", "systemctl list-unit-files --no-pager; echo; systemctl --failed --no-pager"},
		{"boot.txt", "cat /proc/cmdline; command -v proxmox-boot-tool && proxmox-boot-tool status; command -v efibootmgr && efibootmgr -v"},
	}
	if in.Is("pve") {
		l = append(l, InventoryCmd{"pve-version.txt", "pveversion -v"},
			InventoryCmd{"pve-guests.txt", "qm list; echo; pct list"},
			InventoryCmd{"pve-storage.txt", "pvesm status"},
			InventoryCmd{"pve-cluster.txt", "pvecm status; ha-manager status"})
	}
	if in.Ceph {
		for _, c := range []InventoryCmd{
			{"ceph-status.txt", "c -s; echo; c health detail; echo; c versions; echo; c df detail"},
			{"ceph-osd.txt", "c osd tree; echo; c osd df tree; echo; c osd dump"},
			{"ceph-pools.txt", "c osd pool ls detail; echo; c osd pool autoscale-status; echo; c osd erasure-code-profile ls"},
			{"ceph-crush.txt", "c osd getcrushmap 2>/dev/null | crushtool -d -"},
			{"ceph-monitors.txt", "c mon dump; echo; c mgr stat; echo; c fs dump"},
			{"ceph-config.txt", "c config dump; echo; c mgr module ls"},
			{CephKeys, "c auth export 2>/dev/null"},
		} {
			// Without a quorum every ceph command would hang, so ask once first.
			c.Cmd = "c() { timeout 12 ceph \"$@\"; }; c mon stat >/dev/null 2>&1 || { echo " + CephSilent + "; exit 0; }; " + c.Cmd
			l = append(l, c)
		}
		// Which disk holds which OSD of this host; it does not need the monitors.
		l = append(l, InventoryCmd{"ceph-disks.txt", "ceph-volume lvm list"})
	}
	if in.Is("pbs") {
		l = append(l, InventoryCmd{"pbs-version.txt", "proxmox-backup-manager versions --verbose"},
			InventoryCmd{"pbs-datastore.json", "proxmox-backup-manager datastore list --output-format json-pretty"},
			InventoryCmd{"pbs-remote.json", "proxmox-backup-manager remote list --output-format json-pretty"},
			InventoryCmd{"pbs-sync.json", "proxmox-backup-manager sync-job list --output-format json-pretty"},
			InventoryCmd{"pbs-verify.json", "proxmox-backup-manager verify-job list --output-format json-pretty"},
			InventoryCmd{"pbs-prune.json", "proxmox-backup-manager prune-job list --output-format json-pretty"})
	}
	return l
}

func (c *Client) RunInventory(i InventoryCmd) ([]byte, error) {
	return c.Output("timeout 40 sh -c " + Quote("{ "+i.Cmd+"; } 2>&1; true"))
}

// ConfigPaths is everything that describes a host, relative to /.
func ConfigPaths(rootHome bool, extra []string) []string {
	p := []string{"etc", "var/lib/pve-cluster", "var/lib/pve-firewall", "var/lib/proxmox-backup", "var/lib/ceph/bootstrap-osd",
		"var/spool/cron/crontabs", "usr/local/bin", "usr/local/sbin", "usr/local/etc", "usr/local/lib/systemd",
		"boot/grub/grub.cfg", "boot/grub/custom.cfg"}
	if rootHome {
		p = append(p, "root")
	} else {
		p = append(p, "root/.ssh", "root/.bashrc", "root/.profile", "root/.bash_aliases", "root/.zshrc", "root/.gitconfig", "root/.config")
	}
	for _, e := range extra {
		if e = strings.Trim(strings.TrimSpace(e), "/"); e != "" {
			p = append(p, e)
		}
	}
	return p
}

// ConfigScript streams the existing paths as a tar archive. Exit status 1 from
// tar only means that a file changed while being read, so it is reported apart.
func ConfigScript(paths, excludes []string) string {
	ex := []string{"etc/pve/.rrd", "etc/pve/.clusterlog", "etc/udev/hwdb.bin", "root/.cache", "var/lib/proxmox-backup/active-operations"}
	for _, e := range excludes {
		if e = strings.TrimPrefix(strings.TrimSpace(e), "/"); e != "" {
			ex = append(ex, e)
		}
	}
	var b strings.Builder
	b.WriteString("cd / || exit 9\nset --\nfor p in")
	for _, p := range paths {
		b.WriteString(" " + Quote(p))
	}
	b.WriteString("; do if [ -e \"$p\" ] || [ -L \"$p\" ]; then set -- \"$@\" \"./$p\"; fi; done\n")
	b.WriteString("tar --create --file=- --format=pax --numeric-owner --ignore-failed-read --anchored --no-wildcards-match-slash")
	for _, e := range ex {
		b.WriteString(" --exclude=" + Quote("./"+strings.TrimSuffix(e, "/")))
	}
	b.WriteString(" -- \"$@\"\nr=$?\nif [ $r -eq 1 ]; then echo 'PROXSTASH-CHANGED' >&2; exit 0; fi\nexit $r")
	return b.String()
}

// Fingerprint describes a pinned key for display.
func Fingerprint(pinned string) string {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pinned))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(k)
}
