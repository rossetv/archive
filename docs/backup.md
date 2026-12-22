# Backup and restore

## What is backed up

Each night at 03:30 UTC Archive writes a consistent copy of its database, taken while it runs, to:

```
/data/backup/archive-YYYYMMDD.db
```

The last three are kept. A file-level backup of the whole data folder therefore always holds a usable database copy, plus the document files. Back up the key file as well if it lives elsewhere (`ARCHIVE_KEY`); without it, stored AI keys and mailbox passwords must be entered again.

Back up the folder to somewhere other than the machine it runs on, and do not treat the key as separate protection if both go to the same place (see the README).

## Restore

Try this once before you rely on it. Put the snapshot's date in place of `YYYYMMDD` (`docker run --rm -v archive-data:/data alpine ls /data/backup` lists them).

```sh
docker stop archive
docker run --rm -v archive-data:/data alpine sh -c \
  'cp /data/backup/archive-YYYYMMDD.db /data/archive.db && rm -f /data/archive.db-wal /data/archive.db-shm &&
   chown 65532:65532 /data/archive.db'
docker start archive
```

The `-wal` and `-shm` files belong to the database you replaced. Left in place, SQLite could apply them to the restored copy, so delete them. The `chown` matters when `archive.db` was missing: the copy would belong to root, and Archive runs as user 65532.

Documents added after the snapshot are missing from the database. Their files are now unreferenced, and the nightly clean-up moves unreferenced files to `orphans/<ab>/<sha>` in the data folder and deletes them after 30 days. The database no longer knows them, so moving a file back does not bring the document back: upload it again from `orphans/<ab>/<sha>` before then. The log lists each file moved, with its sha and new path.

The Archive image has no shell, so reach the data folder from another container. With a named volume:

```sh
docker run --rm -v archive-data:/data alpine ls /data/orphans
docker run --rm -v archive-data:/data -v "$PWD":/out alpine cp /data/orphans/<ab>/<sha> /out/recovered
```

The file has no extension: name the copy with the right one for the file type (`recovered.pdf`, `recovered.jpg`) so it opens and uploads cleanly. Replace `archive-data` with your volume's name (`docker volume ls`). The same two commands with `-v` pointing at a folder work for a bind mount.

## If the key file is lost

Archive starts with a new key, and what was encrypted with the old one cannot be read: enter the AI keys and the mailbox password again. Authenticator codes are lost too, and a password alone no longer signs anyone in: each person who used one asks an admin for a recovery link, then sets up a new code or a passkey. A key file that exists but has the wrong size is never overwritten: Archive stops and names the file so you can restore it from a backup.

## Move to another machine

On the old machine, stop Archive and pack the whole data volume. The file holds your documents and the key, so keep it private.

```sh
docker stop archive
docker run --rm -v archive-data:/data -v "$PWD":/out alpine sh -c \
  'umask 077 && tar czf /out/archive-data.tar.gz -C /data . && chown "$0" /out/archive-data.tar.gz' "$(id -u):$(id -g)"
```

Copy `archive-data.tar.gz` to the new machine (and the key file, if `ARCHIVE_KEY` keeps it outside the volume). In the folder that holds it, **before** the first start:

```sh
docker run --rm -v archive-data:/data -v "$PWD":/in alpine sh -c \
  'tar xzf /in/archive-data.tar.gz -C /data && chown -R 65532:65532 /data'
```

Then start Archive with the `docker run` command in the [README](../README.md#run-it). You should see the sign-in page and, once in, your documents. No setup link is logged. Passkeys keep working at the same address; for a new one see [first run and recovery](running.md#first-run-and-recovery).

### With only a snapshot and the files

If the old machine is gone, gather in one folder the `files/` folder, `archive.key` and the newest `archive-YYYYMMDD.db`. The new volume must be empty: if Archive has already started on this new machine, run `docker rm -f archive` and `docker volume rm archive-data` there first.

```sh
docker run --rm -v archive-data:/data -v "$PWD":/in alpine sh -c \
  'cp -r /in/files /in/archive.key /data/ && cp /in/archive-YYYYMMDD.db /data/archive.db && chown -R 65532:65532 /data'
```

The snapshot must be named `archive.db`, the only database Archive opens. Under its dated name Archive starts an empty library, and the nightly clean-up moves your files to `orphans/` and deletes them 30 days later. Then start it as above.
