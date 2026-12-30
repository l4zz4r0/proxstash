package remote

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestLookup(t *testing.T) {
	key := func() ssh.PublicKey {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		k, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b := key(), key()
	f := filepath.Join(t.TempDir(), "known_hosts")
	lines := knownhosts.Line([]string{"10.0.0.1"}, a) + "\n" + knownhosts.Line([]string{knownhosts.HashHostname("[10.0.0.2]:2222")}, a) + "\n"
	if err := os.WriteFile(f, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		addr string
		port int
		k    ssh.PublicKey
		want string
	}{
		{"10.0.0.1", 22, a, KnownYes}, {"10.0.0.1", 22, b, KnownChanged}, {"10.0.0.1", 2222, a, ""},
		{"10.0.0.2", 2222, a, KnownYes}, {"10.0.0.2", 2222, b, KnownChanged}, {"10.0.0.9", 22, a, ""},
	} {
		if got := lookup([]string{f + ".assente", f}, c.addr, c.port, c.k); got != c.want {
			t.Errorf("%s:%d = %q, want %q", c.addr, c.port, got, c.want)
		}
	}
}
