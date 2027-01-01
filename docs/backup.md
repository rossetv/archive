# Backup and restore

![Every night Archive copies its database into the backup folder and keeps the last three. Point your own backup tool at the whole /data folder and keep the copy on another machine.](images/backup.svg)

The nightly copy is made at 03:30 UTC, as `/data/backup/archive-YYYYMMDD.db`.

The commands below use `alpine`, since the Archive image has no shell. Replace `archive-data` if your volume has another name, or with the folder of a bind mount.

## Restore

Try it once before you need it. List the snapshots, then put a date in place of `YYYYMMDD`:

```sh
docker run --rm -v archive-data:/data alpine ls /data/backup
```

```sh
docker stop archive
docker run --rm -v archive-data:/data alpine sh -c \
  'cp /data/backup/archive-YYYYMMDD.db /data/archive.db && rm -f /data/archive.db-wal /data/archive.db-shm &&
   chown 65532:65532 /data/archive.db'
docker start archive
```

Documents added after the snapshot are no longer listed, but their files are still there: see the next section.

Archive refuses to start when its documents are there and `archive.db` is not. That is the time to restore.

## Going back past the attributes upgrade

The version that brought [attributes](documents.md#attributes) changes the database when it first starts. If there are documents, it first copies the database to `/data/backup/archive-before-attributes-YYYYMMDD.db`, and does not upgrade if it cannot write the copy. The nightly run removes the copy once it is 30 days old.

**Never start an older version on the upgraded database.** It would open it and write to it. (From this version on, Archive refuses to start on a database that a newer one wrote.)

To go back, restore the copy and run an older image. What was added or changed since the upgrade is lost. If something updates the image for you, stop it first.

```sh
docker stop archive
docker rm archive
docker run --rm -v archive-data:/data alpine sh -c \
  'cp /data/backup/archive-before-attributes-YYYYMMDD.db /data/archive.db && rm -f /data/archive.db-wal /data/archive.db-shm &&
   chown 65532:65532 /data/archive.db'
```

Then run the [install command](../README.md#install) with the dated tag of the version you had, such as `ghcr.io/rossetv/archive:YYYY.MM.DD`, in place of `latest`.

## Files no document knows

After a restore, Settings may say that some files belong to no document. Archive never deletes these (they sit in `files/files/<ab>/<sha>`). **Many of them usually means the wrong snapshot**: restore the right one and they sort themselves out at the next nightly clean-up.

**To keep them**, copy them out, give each its ending (`.pdf`, `.jpg`) and upload them again:

```sh
docker run --rm -v archive-data:/data -v "$PWD/recovered":/out -w /data alpine sh -c 'while read -r f; do cp "$f" /out/; done < unknown-files.txt'
```

**To delete them**, wait for the nightly clean-up after a restore, so that the list is current. This cannot be undone:

```sh
docker run --rm -v archive-data:/data -w /data alpine sh -c 'while read -r f; do [ "$f" -nt unknown-files.txt ] || rm -f "$f"; done < unknown-files.txt'
```

The note in Settings goes at the next clean-up.

## Move to another machine

1. On the old machine, pack the volume. The file holds your documents and the key, so keep it private.

   ```sh
   docker stop archive
   docker run --rm -v archive-data:/data -v "$PWD":/out alpine sh -c \
     'umask 077 && tar czf /out/archive-data.tar.gz -C /data . && chown "$0" /out/archive-data.tar.gz' "$(id -u):$(id -g)"
   ```

2. Copy it to the new machine. Unpack it there **before** Archive first starts:

   ```sh
   docker run --rm -v archive-data:/data -v "$PWD":/in alpine sh -c \
     'tar xzf /in/archive-data.tar.gz -C /data && chown -R 65532:65532 /data'
   ```

3. Run the [install command](../README.md#install). If the address changed, see [Locked out](locked-out.md#your-address-changed).

**Only have a backup copy?** Put its `files/` folder, `archive.key` and newest `archive-YYYYMMDD.db` in one folder, and use this as step 2, on an empty volume:

```sh
docker run --rm -v archive-data:/data -v "$PWD":/in alpine sh -c \
  'cp -r /in/files /in/archive.key /data/ && cp /in/archive-YYYYMMDD.db /data/archive.db && chown -R 65532:65532 /data'
```

## The key file

`archive.key` unlocks the AI keys, email passwords (the Amazon secret access key among them), authenticator codes and remembered PDF passwords in the database. It protects a leaked database, not a leaked `/data` folder, which holds both. To keep them apart, point `ARCHIVE_KEY` at a file on another volume, and back that up too.

**Lost it?** Archive starts with a new one. Enter the AI keys and email passwords again; remembered PDF passwords have to be typed again too. People who used an authenticator code need a [recovery link](locked-out.md).
