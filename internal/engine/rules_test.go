package engine

import (
	"testing"

	"proxstash/internal/archive"
	"proxstash/internal/model"
)

func TestRefuse(t *testing.T) {
	alone := place{PVE: true, Mounted: true}
	f := func(p string) archive.Entry { return archive.Entry{Path: p, Type: "file", SHA256: "x", Mode: 0o644} }
	for _, p := range []string{"etc/nut/ups.conf", "etc/cron.d/x", "etc/vzdump.conf", "etc/systemd/system/a.service", "usr/local/bin/s", "var/spool/cron/crontabs/root",
		"root/.bashrc", "opt/x/y", "etc/proxmox-backup/datastore.cfg", "etc/hosts2", "etc/pve/storage.cfg", "etc/pve/jobs.cfg", "etc/pve/firewall/100.fw", "etc/pve/firewall/cluster.fw",
		"etc/pve/nodes/n/qemu-server/100.conf", "etc/pve/nodes/n/lxc/1.conf", "etc/pve/nodes/n/host.fw", "etc/pve/priv/storage/nas.pw"} {
		if why := refuse(f(p), alone); why != "" {
			t.Errorf("%s refused: %s", p, why)
		}
	}
	never := []string{"etc/network/interfaces", "etc/network/interfaces.d/x", "etc/hosts", "etc/resolv.conf", "etc/fstab", "etc/ssh/sshd_config", "root/.ssh/authorized_keys", "home/u/.ssh/id",
		"etc/shadow", "etc/passwd-", "etc/pam.d/sshd", "etc/sudoers.d/x", "etc/default/grub", "etc/modprobe.d/x.conf", "etc/kernel/cmdline", "etc/udev/rules.d/x", "etc/lvm/lvm.conf",
		"etc/systemd/system/mnt-disk.mount", "etc/systemd/logind.conf", "etc/systemd/network/10.link", "etc/ceph/ceph.client.admin.keyring", "etc/corosync/corosync.conf",
		"var/lib/pve-cluster/config.db", "var/lib/ceph/bootstrap-osd/k", "boot/grub/grub.cfg", "usr/bin/x", "etc/proxmox-backup/shadow.json", "etc/proxmox-backup/proxy.key",
		"etc/pve/corosync.conf", "etc/pve/ceph.conf", "etc/pve/user.cfg", "etc/pve/priv/shadow.cfg", "etc/pve/priv/authkey.key", "etc/pve/pve-root-ca.pem", "etc/pve/nodes/n/pve-ssl.key",
		"etc/pve/ha/resources.cfg", "etc/pve/sdn/zones.cfg", "etc/pve/.version", "etc/pve/nodes/n/lrm_status", "etc/../bin/x", "/etc/x", "etc//x", "../x"}
	for _, p := range never {
		if refuse(f(p), alone) == "" {
			t.Errorf("%s accepted", p)
		}
	}
	for _, at := range []place{{PVE: true, Mounted: true, Cluster: true}, {PVE: true}, {Mounted: true}, {}} {
		if refuse(f("etc/pve/storage.cfg"), at) == "" || refuse(f("etc/pve/nodes/n/lxc/1.conf"), at) == "" {
			t.Errorf("/etc/pve accepted with %+v", at)
		}
		if refuse(f("etc/nut/ups.conf"), at) != "" {
			t.Errorf("local file refused with %+v", at)
		}
	}
	link, suid := f("etc/x"), f("usr/local/bin/x")
	link.Type, suid.Mode = "link", 0o4755
	if refuse(link, alone) == "" || refuse(suid, alone) == "" {
		t.Error("link or setuid program accepted")
	}
}

func TestArchiveHost(t *testing.T) {
	c := &model.Config{Hosts: []model.Host{{ID: "1", Name: "PVE1"}, {ID: "2", Name: "Lab"}, {ID: "3", Name: "lab"}}, Jobs: []model.Job{{ID: "j", HostID: "2"}}}
	id := func(p string) string {
		if h := ArchiveHost(c, p); h != nil {
			return h.ID
		}
		return ""
	}
	if id("old-name/x-j/f") != "2" || id("pve1/x-gone/f") != "1" || id("lab/x-gone/f") != "" || id("none/x-gone/f") != "" {
		t.Error("wrong host")
	}
}

func TestParents(t *testing.T) {
	all := map[string]archive.Entry{"etc/a": {Path: "etc/a", Type: "dir", Mode: 0o700}}
	l := parents(all, "etc/a/b/c")
	if len(l) != 3 || l[0].Path != "etc" || l[1].Mode != 0o700 || l[2].Path != "etc/a/b" || l[2].Mode != 0o755 {
		t.Error(l)
	}
}
