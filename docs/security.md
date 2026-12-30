# Security

## Credentials

Hosts, destinations, passwords and passphrases are stored in `config.vault`, encrypted with XChaCha20-Poly1305 and a random key. That key is protected in one of two ways:

| Choice | How | Limit |
|---|---|---|
| No password | Key kept in `vault.key`, readable by your user only | Anyone who can read your files can read the credentials |
| Master password | Argon2id (3 passes, 64 MB) | Entered at every start; if lost, you enter everything again |

The history (`history.json`) is not encrypted. It holds host and backup names, results and messages, never passwords.

## Connections to hosts

- On first contact you see the server's fingerprint and confirm it, unless you already did with `ssh` on this computer. If it changes later, the connection is refused.
- After reinstalling a host: *Edit*, then *Forget* next to its identity, and check again.
- Root permissions are needed because the files to save are reserved. A user with passwordless sudo is equivalent to root.
- If you change a host's address, the saved password is not sent to the new one.

## Backups

They contain private keys, password hashes and, where present, every Ceph key (`inventory/ceph-users.keyring`). **Consider encryption**, especially off site. It is off until you turn it on. Data is encrypted as it arrives, so it never touches the disk in the clear.

Keep the passphrase somewhere else too, such as a password manager.

The `.sha256` file next to each archive detects accidental damage, not tampering: whoever can change the archive can change the checksum. With encryption, altered content is rejected when opened.

Anyone holding a destination's credentials can delete the backups in it. A second copy on a disk that is usually disconnected, or an S3 bucket with object lock, protects against that.

## Restoring

ProxStash writes to a host only when you confirm a restore or its undoing. The choice is checked by the program, not only by the window: refused files stay refused, and links and programs with special permissions are never written. Content is compared with the checksum in the backup before it replaces anything, but whoever can alter an unencrypted backup can alter that too: look at the differences first.

The files replaced are kept on your computer (see [Restoring](restore.md)), readable by your user only, and encrypted with the backup's passphrase if it has one.

## Samba shares

Traffic is always signed, so it cannot be altered on the way, but it is encrypted only if the server requires it. Guest access and SMB1 are not supported.

## The interface

It answers only on `127.0.0.1`, on a random port. The window opens with a single-use code, and requests without a session are refused, including those from other sites open in the browser. It does not protect against malicious programs running as your own user.

## Reporting a problem

Please report vulnerabilities privately through the *Security* tab of the repository rather than in a public issue.
