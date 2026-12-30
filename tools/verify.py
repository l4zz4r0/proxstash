#!/usr/bin/env python3
"""Check a configuration backup without using ProxStash.

Reads the archive again and compares it with the host. On the host it only runs
find and sha256sum, and writes nothing. It shows file names, never their content.

  verify.py root@ADDRESS                 uses that host's latest backup in your home folder
  verify.py root@ADDRESS --file ARCHIVE
"""
import argparse, hashlib, io, json, os, re, shlex, subprocess, sys, tarfile

EXCLUDED = ("etc/pve/.rrd", "etc/pve/.clusterlog", "etc/udev/hwdb.bin")
# Files that a running host keeps rewriting.
LIVE = re.compile(r"^(etc/pve/\.|etc/pve/(nodes/[^/]+/lrm_status|ha/|authkey\.pub|priv/(lock/|authkey|.*\.tfa))|var/lib/pve-cluster/|"
                  r"var/lib/pve-firewall/|var/lib/proxmox-backup/|etc/(lvm/(backup|archive)/|zfs/zpool\.cache|resolv\.conf))")

p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
p.add_argument("host")
p.add_argument("--file")
p.add_argument("-p", dest="port", default="22")
p.add_argument("-i", dest="key")
a = p.parse_args()
if a.host.startswith("-"):
    p.error("invalid host")
problems = 0


def result(ok, text):
    global problems
    problems += not ok
    print(("  OK      " if ok else "  PROBLEM ") + text)


def listing(title, names, most=25):
    if names:
        print(f"  {title}: {len(names)}")
        for n in sorted(names)[:most]:
            print("            /" + n)
        if len(names) > most:
            print(f"            … and {len(names) - most} more")


def ssh(script, data=b""):
    c = ["ssh", "-p", a.port, *(["-i", a.key] if a.key else []), "--", a.host, "bash -c " + shlex.quote("export LC_ALL=C; cd / || exit 1; " + script)]
    r = subprocess.run(c, input=data, stdout=subprocess.PIPE)
    if r.returncode == 255:
        sys.exit("SSH connection failed")
    return r


def latest():
    """The newest backup of this host: the folder name is chosen by the user, so read the manifests."""
    name = ssh("hostname").stdout.decode().strip()
    found = []
    for d, sub, files in os.walk(os.path.expanduser("~")):
        sub[:] = [s for s in sub if not s.startswith(".")]
        found += [os.path.join(d, f) for f in files if re.match(r"config_.+_\d{8}-\d{6}\.tar\.gz$", f)]
    for f in sorted(found, key=lambda f: re.search(r"_(\d{8}-\d{6})\.", f).group(1), reverse=True):
        try:
            with tarfile.open(f) as t:
                if json.load(t.extractfile("manifest.json"))["host"] == name:
                    return f
        except (OSError, KeyError, ValueError, tarfile.TarError):
            continue
    sys.exit(f"No unencrypted backup of {name} in your home folder. Name one with --file")


archive = a.file or latest()
print("Archive:", archive)

print("\n1. Is the archive intact?")
raw = open(archive, "rb").read()
try:
    same = hashlib.sha256(raw).hexdigest() == open(archive + ".sha256").read().split()[0]
    result(same, "same checksum as the .sha256 file" if same else "checksum differs from the .sha256 file: the archive was altered")
except OSError:
    result(False, "the .sha256 file is missing")
if archive.endswith(".age"):
    try:
        raw = subprocess.run(["age", "-d", archive], stdout=subprocess.PIPE, check=True).stdout
    except (OSError, subprocess.CalledProcessError):
        sys.exit("Cannot decrypt it: the age program and the passphrase are needed")
inside, inventory, manifest = {}, {}, None
try:
    with tarfile.open(fileobj=io.BytesIO(raw), mode="r:gz") as t:
        for m in t:
            if m.isreg():
                b = t.extractfile(m).read()
                if m.name.startswith("files/"):
                    inside[m.name[6:]] = hashlib.sha256(b).hexdigest()
                elif m.name.startswith("inventory/"):
                    inventory[m.name[10:]] = len(b)
                elif m.name == "manifest.json":
                    manifest = json.loads(b)
except (OSError, EOFError, ValueError, tarfile.TarError) as e:
    sys.exit(f"  PROBLEM the archive is damaged: {e}")
except Exception as e:  # zlib.error has no common base class
    sys.exit(f"  PROBLEM the archive is damaged: {e}")
if manifest is None:
    sys.exit("  PROBLEM the manifest is missing: incomplete archive")
entries = {e["path"]: e.get("sha256") for e in manifest["entries"] if e["type"] == "file"}
result(entries == inside, f"{len(inside)} files, all matching the manifest" if entries == inside else "the files do not match the manifest")
result(not manifest["warnings"], "no warnings during the backup" if not manifest["warnings"] else "warnings: " + "; ".join(manifest["warnings"]))
empty = [n for n, s in inventory.items() if not s]
print(f"  Host {manifest['host']}, {manifest['version']}, {manifest['created'][:16]}, {len(inventory)} inventory files" + (f" (empty: {', '.join(sorted(empty))})" if empty else ""))

print("\n2. Is everything in the host's /etc there?")
r = ssh("find etc -type f -print0")
on_host = {os.fsdecode(n) for n in r.stdout.split(b"\0") if n}
if not on_host:
    sys.exit("  PROBLEM the host did not return its list of files")
missing = {n for n in on_host if n not in inside and not n.startswith(EXCLUDED)}
serious = {n for n in missing if not LIVE.match(n)}
result(not serious, f"{len(on_host)} files on the host, {len(serious)} not in the backup")
listing("Not in the backup", serious)
listing("Not in the backup, but temporary Proxmox files", missing - serious)

print("\n3. Is the content the same as on the host now?")
names = sorted(inside)
r = ssh("xargs -0 sha256sum -z -- 2>/dev/null", b"".join(os.fsencode(n) + b"\0" for n in names))
now = {os.fsdecode(line[66:]): line[:64].decode() for line in r.stdout.split(b"\0") if line}
print(f"  {sum(now.get(n) == inside[n] for n in names)} identical files out of {len(names)}")
changed = {n for n in names if now.get(n) != inside[n]}
odd = {n for n in changed if not LIVE.match(n)}
result(not odd, "no unexpected differences" if not odd else f"{len(odd)} differences to look at (normal only if you changed those files after the backup)")
listing("Different or gone", odd)
listing("Different, but constantly updated by Proxmox", changed - odd)

if "pve" in manifest["roles"]:
    print("\n4. Are all the virtual machines and containers there?")
    conf = re.compile(r"etc/pve/nodes/([^/]+)/(qemu-server|lxc)/(\d+)\.conf$")
    def guests(s): return {m.groups() for m in map(conf.match, s) if m}
    h, b = guests(on_host), guests(inside)
    for kind, name in (("qemu-server", "VMs"), ("lxc", "Containers")):
        x, y = {g for g in h if g[1] == kind}, {g for g in b if g[1] == kind}
        result(x <= y, f"{name}: {len(x)} on the host, {len(y)} in the backup" + (f". Missing: {', '.join(sorted(g[2] for g in x - y))}" if x - y else ""))
    result("etc/pve/storage.cfg" in inside or "etc/pve/storage.cfg" not in on_host, "storage configuration")
    result("var/lib/pve-cluster/config.db" in inside, "cluster database present")

print("\n" + ("Everything matches." if not problems else f"Points to check: {problems}"))
sys.exit(bool(problems))
