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

Documents added after the snapshot are missing from the database. Their files stay where they were, in `files/files/<ab>/<sha>` in the data folder.

## Files no document knows

The nightly clean-up removes only files whose document or held email was deleted. Any other stored file is left where it is: Settings says how many there are, and `unknown-files.txt` in the data folder lists them. Until there are none, the snapshots from before are kept beside the newest three.

**Look first.** Many of them usually means the wrong database: restore the right one as above, and at the next clean-up the files it needs go back by themselves.

The Archive image has no shell, so reach the data folder from another container. Replace `archive-data` with your volume's name (`docker volume ls`), or with the folder of a bind mount.

```sh
docker run --rm -v archive-data:/data alpine cat /data/unknown-files.txt
```

If you want them (documents added after the snapshot you restored), copy them out and upload them again:

```sh
docker run --rm -v archive-data:/data -v "$PWD/recovered":/out -w /data alpine sh -c 'while read -r f; do cp "$f" /out/; done < unknown-files.txt'
```

The files have no extension: give each the right one for its type (`.pdf`, `.jpg`) so it opens and uploads cleanly.

If they are what was deleted, remove them. This cannot be undone, so upload what you want first. After a restore or a change of database, wait for the next clean-up, so the list is current. The note in Settings stays until that clean-up, up to a day after you act.

```sh
docker run --rm -v archive-data:/data -w /data alpine sh -c 'while read -r f; do [ "$f" -nt unknown-files.txt ] || rm -f "$f"; done < unknown-files.txt'
```

If you start Archive with no `archive.db` (or an empty one) in a data folder that still holds document files or snapshots, it stops and says so, and makes no empty archive: restore a snapshot with the commands above.

A deleted document's file is moved to `orphans/<ab>/<sha>` and deleted there after 30 days.

## If the key file is lost

Archive starts with a new key, and what was encrypted with the old one cannot be read: enter the AI keys and the mailbox password again. Authenticator codes are lost too, and a password alone no longer signs anyone in: each person who used one asks an admin for a recovery link, then sets up a new code or a passkey. A key file that exists but has the wrong size is never overwritten: Archive stops and names the file so you can restore it from a backup.

To restore on a new machine, copy the data folder (or the snapshot, document files and key file) into place and start the container.
