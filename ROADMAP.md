# Roadmap

Ideas, in order. None has been started.

1. **Guided restore**: choose files, see the differences from the host, keep a copy of the current ones, apply. Without network and cluster files at first.
2. **Notifications** by Telegram, email and webhook, with an alert when a backup is overdue.
3. **More clouds** through rclone, installed only on your computer.
4. **Proxmox Backup Server as a destination**.

## Current limits

- Manual restore.
- Guests are always copied in full: no incremental copies or deduplication.
- A failed scheduled backup is not retried until its next time, except for connection problems, retried three times a minute apart.
- Desktop notifications on Linux only.
- *Check integrity* on guests compares the checksum but does not decompress the content.
- No yearly retention rule.
- Ceph monitor databases are not saved, on purpose: an old copy can do harm, and the other nodes hold replicas.
- For containers on storage without snapshots, `vzdump` may switch to suspend mode and use temporary space in `/var/tmp` on the host.
