package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	for _, s := range []string{"", "a b", `it's "$HOME" \ ` + "`id`", "riga\ndue"} {
		out, err := exec.Command("sh", "-c", "printf %s "+Quote(s)).Output()
		if err != nil || string(out) != s {
			t.Errorf("%q -> %q, %v", s, out, err)
		}
	}
}

// Unprivileged containers make vzdump read its scratch folder as a mapped user.
func TestGuestScratchFolder(t *testing.T) {
	bin := t.TempDir()
	fake := "#!/bin/bash\nwhile [ $# -gt 0 ]; do [ \"$1\" = --dumpdir ] && d=$2; shift; done\nmkdir \"$d/x.tmp\"\nstat -c '%a %n' \"$d\" \"$d/x.tmp\"\nexit ${ESITO:-0}\n"
	if err := os.WriteFile(filepath.Join(bin, "vzdump"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"0", "7"} {
		c := exec.Command("bash", "-c", "umask 077\n"+GuestScript(900, "snapshot"))
		c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ESITO="+code)
		out, err := c.Output()
		if (err == nil) != (code == "0") {
			t.Fatalf("exit status lost: %v", err)
		}
		l := strings.Fields(string(out))
		if len(l) != 4 || l[0] != "711" || l[2] != "755" {
			t.Fatalf("scratch folder not traversable: %q", out)
		}
		if _, err := os.Stat(l[1]); !os.IsNotExist(err) {
			t.Fatal("scratch folder left on the host")
		}
	}
}

// runInventory executes an inventory command with a fake ceph in the PATH.
func runInventory(t *testing.T, ceph, name string) string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ceph"), []byte("#!/bin/sh\n"+ceph), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, i := range Inventory(Info{Ceph: true}) {
		if i.Name == name {
			c := exec.Command("sh", "-c", "sh -c "+Quote("{ "+i.Cmd+"; } 2>&1; true"))
			c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := c.Output()
			if err != nil {
				t.Fatal(err)
			}
			return string(out)
		}
	}
	t.Fatal("missing " + name)
	return ""
}

func TestCephInventory(t *testing.T) {
	keyring := "[client.admin]\n\tkey = AQ==\n"
	if got := runInventory(t, "case \"$*\" in 'auth export') echo rumore >&2; printf '"+strings.ReplaceAll(keyring, "\n", "\\n")+"';; esac", CephKeys); got != keyring {
		t.Errorf("keys altered: %q", got)
	}
	if got := runInventory(t, "exit 1", "ceph-osd.txt"); strings.TrimSpace(got) != CephSilent {
		t.Errorf("no quorum: %q", got)
	}
	for _, i := range Inventory(Info{Roles: []string{"pve"}}) {
		if strings.HasPrefix(i.Name, "ceph") {
			t.Error("ceph commands on a host without ceph")
		}
	}
}
