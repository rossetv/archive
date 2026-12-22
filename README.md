# Archive

Archive is a self-hosted document archive in one container. It stores PDFs and photos, reads scans with AI only when they have no text, files each one (title, date, sender, type, tags, person, collection), and lets you and Claude find, read and fix them. Documents arrive by email, by upload in the web app, or from Claude.

## Run it

```sh
docker run -d --name archive -p 8080:8080 \
  -v archive-data:/data \
  ghcr.io/rossetv/archive:latest
docker logs archive        # find the one-time setup link
```

The container runs as uid 65532 and needs a writable `/data`. A named volume works as is; a bind mount must be owned by `65532`.

Put it behind HTTPS at a hostname of your own (for example `archive.example.com`), then:

- On its own: pick **Archive’s own sign-in** at setup. Archive signs people in with passkeys, or a password plus an authenticator code.
- Behind Cloudflare Access: pick **Single sign-on through a gateway** at setup. See [docs/cloudflare.md](docs/cloudflare.md).

Everything else (AI keys, mailbox, users, collections) is set in the web app. Only three environment variables exist: `ARCHIVE_DATA` (default `/data`), `ARCHIVE_ADDR` (default `:8080`) and `ARCHIVE_KEY` (key file, default `/data/archive.key`). More in [docs/running.md](docs/running.md).

## First run

Open the setup link from the log, create the first admin and choose the sign-in mode. If you lock yourself out (wrong gateway audience, lost passkey, forgotten password), run:

```sh
docker exec archive /archive recover
```

It prints a fresh one-time admin sign-in link. After a change of address (name or port), add `--base https://new.example.com` for the link, then update the public address in Settings, Sign-in: `--base` does not change it. If you lose the setup link before any admin exists, restart Archive: it logs a new one.

## Connect Claude

Add `https://archive.example.com/mcp` as a custom connector in Claude. To let Claude send files, open Settings, Capabilities in claude.ai, turn on Code execution and file creation and Allow network egress, and add `archive.example.com` under Additional allowed domains, since Claude uploads by posting the file to a one-time link on your host. Details in [docs/claude.md](docs/claude.md).

## Backup and restore

Every night Archive writes a consistent copy of its database to `/data/backup/archive-YYYYMMDD.db` and keeps the last three. Back up the data folder with any file-level tool.

To restore: stop Archive, replace `archive.db` with a snapshot, delete `archive.db-wal` and `archive.db-shm`, start it. See [docs/backup.md](docs/backup.md).

## What the encryption key protects

API keys and mailbox passwords are stored encrypted with a key Archive creates on first start, in `archive.key` beside the database. That protects you if someone gets a copy of the database alone, such as a leaked backup file. It does not protect you if someone gets the whole data folder, because the key sits in it. To separate them, point `ARCHIVE_KEY` at a file on another volume. If the key is lost Archive still starts; you enter the keys and passwords again (and people who used an authenticator code ask an admin for a recovery link to set it up again). The AI client honours `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` if they are set, and the mailbox connection honours `HTTPS_PROXY` and `NO_PROXY`.

## Changing settings from a script

Where an answer from the settings API has a `version`, send it back with your change. The change is then refused (409, `"stale": true`) if someone altered that thing after you read it. Without a `version` you can still add and rename, but a change that would drop a collection, a rule, an email sender or somebody's group is refused.

## Licence

GPL-3.0, see [LICENSE](LICENSE).
