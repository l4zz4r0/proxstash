package remote

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	KnownYes     = "yes"     // the user already approved this key with ssh
	KnownChanged = "changed" // ssh knows this server with another key
)

func knownFiles() []string {
	var l []string
	if h, err := os.UserHomeDir(); err == nil {
		l = append(l, filepath.Join(h, ".ssh", "known_hosts"))
	}
	return append(l, "/etc/ssh/ssh_known_hosts")
}

type hostAddr string

func (hostAddr) Network() string  { return "tcp" }
func (a hostAddr) String() string { return string(a) }

// lookup compares a server's key with the OpenSSH records of this computer.
func lookup(files []string, address string, port int, k ssh.PublicKey) string {
	addr := net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(port))
	out := ""
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		check, err := knownhosts.New(f)
		if err != nil {
			continue // an unreadable record proves nothing: ask the user
		}
		err = check(addr, hostAddr(addr), k)
		var ke *knownhosts.KeyError
		var re *knownhosts.RevokedError
		switch {
		case err == nil:
			out = KnownYes
		case errors.As(err, &re):
			return KnownChanged
		case errors.As(err, &ke):
			for _, w := range ke.Want {
				if w.Key.Type() == k.Type() {
					return KnownChanged
				}
			}
		}
	}
	return out
}
