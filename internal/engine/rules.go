package engine

import (
	"io/fs"
	"path"
	"strings"

	"proxstash/internal/archive"
	"proxstash/internal/i18n"
)

// place is what matters of a host when deciding whether a file may be restored.
type place struct {
	PVE     bool // it runs Proxmox VE
	Cluster bool // it belongs to a cluster
	Mounted bool // /etc/pve is the live one
}

// under reports whether p is one of the names, or lies inside one ending with /.
func under(p string, names ...string) bool {
	for _, n := range names {
		if p == strings.TrimSuffix(n, "/") || strings.HasSuffix(n, "/") && strings.HasPrefix(p, n) {
			return true
		}
	}
	return false
}

// refuse says why a file of a backup must not be put back by the program, or ""
// if it may. What could cut the host off, stop it from starting or upset a
// cluster is left to the person, who can still compare and extract it.
func refuse(e archive.Entry, at place) string {
	p := e.Path
	base := path.Base(p)
	switch {
	case e.Type != "file" || e.SHA256 == "" || !fs.ValidPath(p):
		return i18n.T("not an ordinary file")
	case e.Mode&0o6000 != 0:
		return i18n.T("program with special permissions")
	case strings.Contains("/"+p, "/.ssh/"):
		return i18n.T("access to the host")
	case strings.HasPrefix(p, "etc/pve/"):
		return refusePVE(strings.TrimPrefix(p, "etc/pve/"), at)
	case strings.HasPrefix(p, "etc/proxmox-backup/"):
		if under(p, "etc/proxmox-backup/user.cfg", "etc/proxmox-backup/acl.cfg", "etc/proxmox-backup/shadow.json", "etc/proxmox-backup/token.shadow",
			"etc/proxmox-backup/tfa.json", "etc/proxmox-backup/domains.cfg") || strings.HasSuffix(p, ".key") || strings.HasSuffix(p, ".pub") || strings.HasSuffix(p, ".pem") || strings.HasPrefix(base, ".") {
			return i18n.T("access to the host")
		}
		return ""
	case under(p, "etc/network/", "etc/hosts", "etc/hostname", "etc/resolv.conf", "etc/hosts.allow", "etc/hosts.deny", "etc/nftables.conf", "etc/nftables/",
		"etc/iptables/", "etc/frr/", "etc/openvswitch/", "etc/wireguard/", "etc/netplan/", "etc/systemd/network/", "etc/dhcp/", "etc/dhcpcd.conf", "etc/gai.conf"):
		return i18n.T("network")
	case under(p, "etc/fstab", "etc/crypttab", "etc/mtab", "etc/lvm/", "etc/zfs/", "etc/iscsi/", "etc/multipath.conf", "etc/multipath/", "etc/mdadm/", "etc/udev/",
		"etc/default/zfs", "etc/exports"),
		strings.HasPrefix(p, "etc/") && (strings.HasSuffix(p, ".mount") || strings.HasSuffix(p, ".automount") || strings.HasSuffix(p, ".swap")):
		return i18n.T("disks")
	case under(p, "etc/default/grub", "etc/default/grub.d/", "etc/grub.d/", "etc/kernel/", "etc/initramfs-tools/", "etc/modprobe.d/", "etc/modules", "etc/modules-load.d/",
		"etc/machine-id", "etc/adjtime", "etc/inittab", "etc/init.d/", "etc/ld.so.conf", "etc/ld.so.conf.d/", "etc/ld.so.cache", "etc/ld.so.preload", "etc/apparmor.d/", "etc/apparmor/"),
		strings.HasPrefix(p, "etc/systemd/") && !strings.HasPrefix(p, "etc/systemd/system/"):
		return i18n.T("system start-up")
	case under(p, "etc/ssh/", "etc/passwd", "etc/passwd-", "etc/shadow", "etc/shadow-", "etc/group", "etc/group-", "etc/gshadow", "etc/gshadow-", "etc/subuid", "etc/subuid-",
		"etc/subgid", "etc/subgid-", "etc/pam.d/", "etc/pam.conf", "etc/security/", "etc/sudoers", "etc/sudoers.d/", "etc/sudo.conf", "etc/nsswitch.conf", "etc/login.defs", "etc/securetty",
		"etc/shells", "etc/sssd/", "etc/ldap/", "etc/krb5.conf", "etc/krb5.keytab", "etc/polkit-1/", "etc/nologin", "etc/profile", "etc/profile.d/"):
		return i18n.T("access to the host")
	case under(p, "etc/ceph/", "etc/corosync/", "etc/default/corosync", "etc/default/ceph"):
		return i18n.T("cluster and Ceph")
	case strings.HasPrefix(p, "etc/"), strings.HasPrefix(p, "usr/local/"), strings.HasPrefix(p, "var/spool/cron/"), strings.HasPrefix(p, "root/"),
		strings.HasPrefix(p, "opt/"), strings.HasPrefix(p, "srv/"), strings.HasPrefix(p, "home/"):
		return ""
	}
	return i18n.T("data of the system")
}

// refusePVE accepts only the known files of /etc/pve that a person edits.
func refusePVE(p string, at place) string {
	d := strings.Split(p, "/")
	ok := under(p, "storage.cfg", "datacenter.cfg", "jobs.cfg", "vzdump.cron", "notifications.cfg", "priv/notifications.cfg", "replication.cfg",
		"virtual-guest/cpu-models.conf") ||
		len(d) == 2 && d[0] == "firewall" && strings.HasSuffix(p, ".fw") ||
		len(d) == 2 && d[0] == "mapping" && strings.HasSuffix(p, ".cfg") ||
		len(d) == 3 && d[0] == "priv" && d[1] == "storage" ||
		len(d) == 3 && d[0] == "nodes" && d[2] == "host.fw" ||
		len(d) == 4 && d[0] == "nodes" && (d[2] == "qemu-server" || d[2] == "lxc") && strings.HasSuffix(p, ".conf")
	switch {
	case at.Cluster:
		return i18n.T("shared by the whole cluster")
	case !at.PVE || !at.Mounted:
		return i18n.T("/etc/pve is not active on the host")
	case ok:
		return ""
	case strings.Contains(p, "ceph") || strings.Contains(p, "corosync") || under(p, "ha/"):
		return i18n.T("cluster and Ceph")
	case strings.HasPrefix(p, "sdn/"):
		return i18n.T("network")
	case under(p, "user.cfg", "domains.cfg", "priv/"):
		return i18n.T("access to the host")
	}
	return i18n.T("data of the system")
}

// caution is what to know before putting a file back.
func caution(p string) string {
	switch {
	case strings.HasPrefix(p, "etc/pve/") && strings.HasSuffix(p, ".fw"):
		return i18n.T("Firewall rules apply at once: wrong ones can cut you off from the host.")
	case strings.HasPrefix(p, "etc/pve/nodes/") && strings.HasSuffix(p, ".conf"):
		return i18n.T("The file describes a virtual machine or container but does not hold its disks. Check that its number does not belong to another one now.")
	case strings.HasPrefix(p, "etc/pve/"):
		return i18n.T("Files in /etc/pve take effect at once.")
	}
	return ""
}

// after is the command that makes a restored file take effect, if one is known.
func after(p string) string {
	for _, h := range [][2]string{
		{"etc/nut/", "systemctl restart nut-driver.target nut-server nut-monitor"},
		{"etc/systemd/system/", "systemctl daemon-reload"},
		{"usr/local/lib/systemd/", "systemctl daemon-reload"},
		{"etc/postfix/", "systemctl reload postfix"},
		{"etc/aliases", "newaliases"},
		{"etc/chrony/", "systemctl restart chrony"},
		{"etc/smartd.conf", "systemctl restart smartmontools"},
		{"etc/default/smartmontools", "systemctl restart smartmontools"},
		{"etc/sysctl.conf", "sysctl --system"},
		{"etc/sysctl.d/", "sysctl --system"},
		{"etc/snmp/", "systemctl restart snmpd"},
		{"etc/proxmox-backup/", "systemctl reload proxmox-backup proxmox-backup-proxy"},
		{"etc/apt/", "apt update"},
	} {
		if under(p, h[0]) {
			return h[1]
		}
	}
	return ""
}
