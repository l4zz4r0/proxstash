# Changelog

## 2.1.0 (30 December 2026)

- **Guided restore**: compare a configuration backup with its host, choose the files to put back and see what would change. The current files are saved on your computer first, and the restore can be undone from *Activity*
- Files that could cut a host off, stop it from starting or upset a cluster can be compared but not restored from the window
- Deleting the last backup in a folder also removes the empty folder

## 2.0.2 (30 December 2026)

- The settings show the licence and open the project page

## 2.0.1 (30 December 2026)

- Archives show hosts with the name you gave them, and stay together when a host is renamed

## 2.0.0 (30 December 2026)

First public release, under the new name ProxStash. It was called ProxCustode before; hosts, backups and settings are taken over at the first start.

- Archives shown as a tree: host, content, date
- Delete a backup straight from its row
- English and Italian interface, following the language of the computer
- Up to five backups at the same time
- Add several hosts at once; servers already approved with ssh need no second confirmation
- Ceph inventory, with users and keys
- Samba and Windows shares as destinations, without mounting them
- Closing the window quits the program, unless background backups are on
