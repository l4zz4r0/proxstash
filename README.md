# ProxStash

**Back up your Proxmox hosts from your own computer, with a graphical interface and nothing installed on the hosts.**

[Italiano](README.it.md)

![The backups page](docs/images/backups.png)

ProxStash connects to Proxmox VE and Proxmox Backup Server over SSH and saves their configuration to a folder, a Samba share, an SFTP server or S3 storage. It only runs programs that Proxmox already includes, and leaves nothing behind.

## What it does

- **Host configuration**: all of `/etc` (with `/etc/pve` or `/etc/proxmox-backup`), the cluster database, root's SSH keys, cron, `/usr/local` scripts, plus an inventory of disks, partitions, ZFS, LVM, network, packages and hardware
- **Clusters and Ceph**: Corosync, pools, CRUSH map, OSDs and their disks, monitors, and Ceph users with their keys
- **Virtual machines and containers** (optional): full `vzdump` copies, streamed straight to the destination without using space on the host
- **Many hosts at once**: paste a list of names and addresses; up to five backups run together
- **Browse, extract, compare**: open any backup, read its files, see exactly what changed between two dates
- **Guided restore** of configuration files: see how the host differs, put back only what you choose, undo if needed
- **Several destinations** for each backup, optional encryption in the open [age](https://age-encryption.org) format, schedules and retention rules
- **English and Italian**, following the language of your computer

![The archives page](docs/images/archives.png)

## Install

Download the package for your system from the [Releases page](https://github.com/l4zz4r0/proxstash/releases).

**Linux**

    tar xzf proxstash-linux-x64.tar.gz
    ./proxstash

Then choose *Settings, Add to menu*.

**Windows**: extract the zip and open `ProxStash.exe`. It is not signed, so SmartScreen may ask for confirmation.

**macOS**: extract the zip, then in a terminal run `xattr -d com.apple.quarantine proxstash && ./proxstash`.

The window uses Chromium, Chrome, Edge, Brave or Vivaldi if installed, otherwise your default browser. The program listens on 127.0.0.1 only.

## First backup

1. **Add a host**: its address and root access over SSH, with a password or a key. An unprivileged user with passwordless sudo works too.
2. **Add a destination**.
3. **Create a backup** and press *Run now*.

For several hosts, use *Hosts, Add several hosts* and paste one `name address` per line. In a cluster, add every node: `/etc/pve` is shared, but network, disks and drivers are not.

## Good to know

- **Guided restore covers ordinary configuration files.** Network, disks, access and cluster files, and virtual machines, are restored by hand: see [Restoring](docs/restore.md). Try it before you need it.
- Closing the window quits the program, after finishing any running backup. Scheduled backups start only while it is open, unless you turn on *Background backups* in the settings.
- Backups contain private keys and password hashes. Encryption is off until you turn it on: see [Security](docs/security.md).
- Guest copies are always full. For many large guests, Proxmox Backup Server is a better tool.
- The contents of PBS datastores are not copied, only the PBS configuration.

## Status

Tested on real hosts: configuration backups of Proxmox VE 9.3 (standalone, and a three-node cluster with Ceph) and Proxmox Backup Server 4.2; backup and restore of an unprivileged container and of a VM with an empty disk; guided restore and undo of single files, in `/etc` and in `/etc/pve`, on a standalone host. **Not yet tested on real systems**: a VM with data, commercial NAS and Windows shares, real S3 services, and the Windows, macOS and Linux ARM builds. Reports are welcome.

## Documentation

[Restoring](docs/restore.md) · [Security](docs/security.md) · [Architecture](docs/architecture.md) · [Development](docs/development.md) · [Roadmap](ROADMAP.md) · [Changelog](CHANGELOG.md)

## Credits and licence

ProxStash is released under the [MIT licence](LICENSE). The licences of the libraries and of the font it includes are in [`licenses/`](licenses).

The idea came from [ProxSave](https://github.com/tis24dev/proxsave), which runs on the host itself and offers guided restore. ProxStash contains none of its code.

This is an independent project, not affiliated with or endorsed by Proxmox Server Solutions GmbH. Proxmox is a registered trademark of its owner.
