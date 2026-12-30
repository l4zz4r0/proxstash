# Architecture

A single Go executable with no system dependencies. It holds the backup engine and a small local web server; the window is a browser in application mode.

    window ── 127.0.0.1 ── web ── engine ─┬─ remote ── SSH ── PVE/PBS host
                            │             ├─ archive
                          vault           └─ dest ── folder, Samba, SFTP, S3

| Path | Purpose |
|---|---|
| `main.go` | Start-up, single instance, closing with the window |
| `internal/model` | Hosts, destinations, backups, runs |
| `internal/vault` | Encrypted configuration |
| `internal/remote` | SSH, server identities, the scripts run on hosts |
| `internal/archive` | Archive format, checks, extraction, comparison |
| `internal/dest` | Destinations |
| `internal/engine` | Queue, schedule, execution, retention, restore and its rules |
| `internal/i18n` | Languages |
| `internal/web` | Local API; `ui/` holds the interface |
| `internal/desktop` | Window, menu, autostart, notifications |

## How a backup runs

1. It opens the destinations. A missing one is reported and the others are used; if all are missing, it stops.
2. It connects to the host and recognises PVE, PBS or both.
3. **Configuration**: it runs read-only commands for the inventory, then receives a `tar` stream and rewrites it as a `.tar.gz`, hashing every file.
4. **Guests**: it runs `vzdump --stdout` for each. The scratch folder under `/var/tmp` is removed at the end. An error discards the incomplete archive.
5. It writes a work file, copies it to the other destinations and finally moves it into the folder that hosts it.
6. It applies retention, only to series that have just received a new archive in that destination.

Up to five backups run together, never two on the same host. Those copying guests run one at a time.

## How a restore runs

1. `MakePlan` compares the manifest with the checksum, owner and permissions of each file on the host. `rules.go` decides what may be restored.
2. `Restore` queues the choice, so it never runs together with a backup of the same host.
3. It reads the whole backup, checks host name and cluster membership again, and downloads the current files to `restores/ID/` as a normal archive. If any differs from the comparison, it stops.
4. For each file it notes it in `journal.json`, then sends the content to a temporary file beside the original. The host checks the checksum, sets owner and permissions, and renames it into place. A lost connection leaves the original untouched and removes the temporary file.
5. Undoing goes through the journal and touches only files that still have the restored content.

## Files

    DESTINATION/
      host/
        backup-name-ID/
          config_host_20261230-020000.tar.gz
          config_host_20261230-020000.tar.gz.sha256
          vzdump-qemu-100-2026_12_30-02_00_10.vma.zst

The list of archives comes from these names, not from a database, so it survives a reinstallation. The final ID ties archives to the backup that made them: do not rename these folders.

A configuration archive holds `files/` (the host's files), `inventory/` (command output) and `manifest.json` (hashes, permissions, owners and warnings).

Folder destinations contain a hidden `.proxstash` marker. If it is missing, the disk is probably not mounted, and nothing is written.

## Retention

An archive stays if at least one rule wants it: the latest N, or the newest of each of the last N days, weeks or months that have a backup. With every rule at zero nothing is deleted.
