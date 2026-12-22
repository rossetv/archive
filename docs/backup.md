# Backup and restore

## What is backed up

Each night (03:30 by default, a setting) Archive writes a consistent copy of its database, taken while it runs, to:

```
/data/backup/archive-YYYYMMDD.db
```

The last three are kept. A file-level backup of the whole data folder therefore always holds a usable database copy, plus the document files. Back up the key file as well if it lives elsewhere (`ARCHIVE_KEY`); without it, stored AI keys and mailbox passwords must be entered again.

Back up the folder to somewhere other than the machine it runs on, and do not treat the key as separate protection if both go to the same place (see the README).

## Restore

Try this once before you rely on it.

```sh
docker stop archive
# in the data folder:
rm -f archive.db-wal archive.db-shm
cp backup/archive-20260101.db archive.db
docker start archive
```

The `-wal` and `-shm` files belong to the database you replaced. Left in place, SQLite could apply them to the restored copy, so delete them.

Documents added after the snapshot are missing from the database. Their files are now unreferenced, and the nightly clean-up moves unreferenced files to `orphans/<ab>/<sha>` in the data folder and deletes them after 30 days. The database no longer knows them, so moving a file back does not bring the document back: upload it again from `orphans/<ab>/<sha>` before then. The log lists each file moved, with its sha and new path.

The Archive image has no shell, so reach the data folder from another container. With a named volume:

```sh
docker run --rm -v archive-data:/data alpine ls /data/orphans
docker run --rm -v archive-data:/data -v "$PWD":/out alpine cp /data/orphans/<ab>/<sha> /out/recovered
```

The file has no extension: name the copy with the right one for the file type (`recovered.pdf`, `recovered.jpg`) so it opens and uploads cleanly. Replace `archive-data` with your volume's name (`docker volume ls`). The same two commands with `-v` pointing at a folder work for a bind mount.

If you start Archive with no `archive.db` in a data folder that still holds document files or snapshots, it stops and says so, and makes no empty archive: rename the snapshot to `archive.db`. The nightly clean-up also leaves every file where it is, and reports an error, when it would take away more than half of them.

## If the key file is lost

Archive starts with a new key, and what was encrypted with the old one cannot be read: enter the AI keys and the mailbox password again. Authenticator codes are lost too, and a password alone no longer signs anyone in: each person who used one asks an admin for a recovery link, then sets up a new code or a passkey. A key file that exists but has the wrong size is never overwritten: Archive stops and names the file so you can restore it from a backup.

To restore on a new machine, copy the data folder (or the snapshot, document files and key file) into place and start the container.
