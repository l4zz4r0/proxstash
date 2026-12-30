# Restoring

ProxStash never writes configuration to a host. You extract the files on your computer and copy them back yourself.

## A virtual machine or a container

1. In *Archives*, open the host, then the guest, and press *Open* on a date.
2. Press *Check integrity*, then *Save a copy* (*Save a decrypted copy* if it is encrypted).
3. Copy the file to the host's backup storage, usually `/var/lib/vz/dump`:

       scp vzdump-qemu-100-….vma.zst root@HOST:/var/lib/vz/dump/

4. Use *Restore* in the Proxmox interface, or on the host:

       qmrestore /var/lib/vz/dump/vzdump-qemu-100-….vma.zst 900 --storage local-lvm --unique
       pct restore 901 /var/lib/vz/dump/vzdump-lxc-101-….tar.zst --storage local-lvm

**For a trial, use a free ID** and do not run the copy together with the original: they would share the same network address. Do not rename the files, because Proxmox recognises them by name.

## A configuration file

1. In *Archives*, open a configuration backup and press *Browse files*.
2. Find the file and press *Extract this file*. It lands in a `files/…` subfolder.
3. On the host, keep a copy of the current file, then replace it.

Extracted files belong to your user and have reduced permissions. The original ones are in `manifest.json` (`mode`, `uid`, `gid`).

## A whole host

Reinstall the same major version of Proxmox (`manifest.json` records it), then bring back **one part at a time**. Do not copy all of `/etc` over a new installation: it holds disk and machine identifiers that are no longer valid.

For Proxmox VE, in this order:

1. **Network**: `files/etc/network/interfaces`, `hosts`, `resolv.conf`. Compare the interface names with `inventory/network.txt`. Work from the console, not over SSH.
2. **Disks**: read `inventory/disks.txt`, `partitions.txt`, `zfs.txt`, `lvm.txt`. Import existing pools; do not format anything until you are sure.
3. **Storage**: `files/etc/pve/storage.cfg` and the credentials in `files/etc/pve/priv/storage/`.
4. **Users and firewall**: `files/etc/pve/user.cfg`, `files/etc/pve/priv/shadow.cfg`, `files/etc/pve/firewall/`.
5. **Guests**: restore their backups. If the disks survived, the files in `files/etc/pve/nodes/NODE/qemu-server/` and `lxc/` are enough.
6. **Scheduled jobs**: `files/etc/pve/jobs.cfg`.

For Proxmox Backup Server the configuration is in `files/etc/proxmox-backup/`, and the way its disks are mounted in `files/etc/fstab` and `files/etc/systemd/system/`. Datastore contents are **not** in the backup.

`var/lib/pve-cluster/config.db` is copied while the service runs and may be inconsistent. Prefer the single files in `/etc/pve`.

## Clusters and Ceph

**One node fails and the others work.** Do not bring back `/etc/pve`, `config.db` or Ceph data from the backup. Remove the failed node from the cluster, reinstall it, join it again and recreate its monitor and OSDs: Ceph recovers the data from the other replicas. From the backup you only need the local parts, such as network, `fstab` and drivers. Follow the Proxmox documentation for your version.

**A Ceph user or key is lost.** The keys are in `inventory/ceph-users.keyring`. Copy only the section you need to a file and run `ceph auth import -i FILE`. Importing the whole file would also bring back the old keys of every other user.

**Every node is lost.** The `inventory/ceph-*.txt` files describe pools, replicas, CRUSH rules and disks, so you can build an equivalent Ceph. Guest disks come from their own backups. If the OSD disks are intact, **do not format them**: monitors can be rebuilt from them, so ask for help first.

## Without ProxStash

`.age` files open with the free `age` program and the backup's passphrase:

    age -d -o config.tar.gz config_….tar.gz.age
    tar xzf config.tar.gz

`sha256sum -c FILE.sha256` checks a file, and `tools/verify.py root@HOST --file FILE` compares a configuration backup with the live host.
