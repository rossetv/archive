# Running Archive

## Container

```sh
docker run -d --name archive --restart unless-stopped \
  -p 8080:8080 -v archive-data:/data \
  ghcr.io/rossetv/archive:latest
```

- Runs as uid 65532. `/data` must be writable by it; a bind mount needs `chown 65532:65532`.
- The image has a health check (`/archive healthcheck`, which asks `/healthz`). It has no shell, so use `docker exec archive /archive ...` for commands.
- Photos and PDFs briefly use 100 to 450 MB while they are converted or read. Give the container a memory limit that allows it; Archive sets its own Go memory limit to 80% of the container's.
- Before an upgrade, have free disk space of about twice the size of `archive.db`, for the database's growth and a new snapshot.

## Update

```sh
docker pull ghcr.io/rossetv/archive:latest
docker stop archive
docker rm archive
```

Then run the `docker run` command above again, with any extra options you added. The data stays in the volume. To stay on one build, use a dated tag such as `ghcr.io/rossetv/archive:YYYY.MM.DD` instead of `latest`.

## Settings from the environment

| Variable | Default | Meaning |
|---|---|---|
| `ARCHIVE_DATA` | `/data` | data folder |
| `ARCHIVE_ADDR` | `:8080` | listen address |
| `ARCHIVE_KEY` | `<data>/archive.key` | encryption key file |

The same can be given as `--data`, `--addr` and `--key`. Everything else is in the web app.

## The data folder

| Path | Holds |
|---|---|
| `archive.db` | the database (plus `-wal` and `-shm` files while running) |
| `archive.key` | the key for stored secrets, unless `ARCHIVE_KEY` moves it |
| `backup/` | nightly database snapshots |
| `orphans/` | a deleted document's file, moved here as `orphans/<ab>/<sha>` and deleted after 30 days |
| `files/` | the documents |
| `cache/` | rebuilt when needed |

## Going back to an older version

An upgrade can rebuild database tables, so going back means restoring a snapshot taken before the upgrade. Only the last three are kept: copy that one somewhere else within a day or two. Anything added or changed after the snapshot is lost.

```sh
docker stop archive
docker run --rm -v archive-data:/data alpine sh -c \
  'cp /data/backup/archive-YYYYMMDD.db /data/archive.db && rm -f /data/archive.db-wal /data/archive.db-shm &&
   chown 65532:65532 /data/archive.db'
docker rm archive
```

Then start the older image with the `docker run` command above.

## HTTPS and the public address

Archive speaks plain HTTP. Put a reverse proxy in front for HTTPS, and set the public address in Settings, Sign-in. The first-run setup screen asks for it too, pre-filled from the address in your browser. It must be the exact HTTPS address people and Claude use: passkeys are tied to its hostname, and with Archive's own sign-in Claude's connector signs in through it.

At first-run setup the public address is required for passkey sign-in and optional for password sign-in. Setup needs HTTPS or localhost: browsers drop the sign-in cookies on plain HTTP at any other address, so Archive refuses setup there. Reach it at `http://localhost:8080` through an ssh tunnel (`ssh -L 8080:localhost:8080 <host>`) or a port published on localhost, finish setup, then set the HTTPS address in Settings, Sign-in.

Uploads are up to 100 MB, so the proxy must accept that. Caddy does by default:

```
archive.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

nginx refuses anything over 1 MB unless told otherwise. Inside your HTTPS `server` block:

```nginx
location / {
    client_max_body_size 101m;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_pass http://127.0.0.1:8080;
}
```

### Behind a proxy or tunnel

Until Archive knows the proxy, everyone shares its address: the log shows only that, and one person's repeated tries can block everyone's sign-in for a minute. Fill in Trusted proxies in Settings, Sign-in:

| Field | Fill in |
|---|---|
| Proxy addresses | the one address the proxy connects from, such as `172.18.0.2`; a range is allowed, up to /8 (IPv4) or /32 (IPv6) |
| Address header | the header the proxy sets or appends the client address to: usually `X-Forwarded-For`, or `CF-Connecting-IP` for a Cloudflare tunnel |

Give the proxy a fixed address and enter that alone. A range trusts everything in it: any machine or container there can claim to be any client address.

Do not name a header the proxy passes through untouched: anyone could forge it.

## Outgoing proxy

If the server reaches the internet only through a proxy, set `HTTPS_PROXY` on the container, for example `-e HTTPS_PROXY=http://proxy.example.com:3128`; the AI calls and the mailbox connection then go through it, except to hosts named in `NO_PROXY`. Name the mail server there if it is on your own network or the proxy serves only the AI. Through a proxy the mail connection needs TLS or STARTTLS. The proxy must allow `CONNECT` to the mail server's port (993, or 143 for STARTTLS), and many proxies allow only 443 until told otherwise.

## Sign-in modes

- Archive's own sign-in: passkeys, or password plus authenticator code, and Archive is its own OAuth server for Claude. Needs nothing else.
- Single sign-on through a gateway (Cloudflare Access): see [cloudflare.md](cloudflare.md).

An admin can change the mode later in Settings, Sign-in.

## First run and recovery

On first start, with no users, Archive logs a one-time setup link. It starts `http://localhost:8080`: replace that with the address you reach Archive at, keep the rest. Open it, create the first admin, pick the mode. If you lose the link, restart Archive: while there are no users, each start logs a new one.

Once an admin exists, `recover` prints a fresh one-time admin sign-in link, valid for one hour (before that, it refuses with "no admin exists yet"). Use it for a wrong gateway value, a lost passkey or authenticator, or a forgotten password, which you then set again under Your account:

```sh
docker exec archive /archive recover
```

At least one person always keeps every permission and every collection. If an older install has nobody like that, `recover` gives its administrator full access and says so.

If the address changed (name or port), give the new one with `--base`. It changes only the printed link:

```sh
docker exec archive /archive recover --base https://new.example.com
```

The link lands on your Account page, where you fix your own passkey or code, or behind a gateway on Sign-in.

The saved public address, which passkeys and Claude's connector use, stays as it was until you change it. After a move, open the link at the new address, choose Sign-in in the account menu, change the address and save, then add a passkey under Your account. Passkeys made for another hostname no longer work, so send a recovery link (Users and groups, their name) to whoever has no other way in.
