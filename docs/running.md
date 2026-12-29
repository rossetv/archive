# Running Archive

![People and Claude reach Archive through your HTTPS proxy. Archive is one container on port 8080, keeps everything in the /data folder, and calls out to your AI provider and, if you use it, to your email: a mailbox or Amazon SES. If you switch confirmations on, it emails them to users through your own mail provider.](images/setup.svg)

`/data` must be writable by user 65532. A named volume is; for a folder of your own, run `chown 65532:65532` on it. Give the container 2 CPUs. Reading a large photo or PDF briefly takes up to about 650 MB of memory.

Give `/data` its own volume with a size limit, so that uploads cannot fill the rest of the disk. Archive stops taking files when about 1 GB is left.

## HTTPS

Archive speaks plain HTTP, so put a proxy in front. Uploads go up to 100 MB. Caddy allows that as it is:

```
archive.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

nginx has to be told, inside your HTTPS `server` block:

```nginx
location / {
    client_max_body_size 101m;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_pass http://127.0.0.1:8080;
}
```

Then fill in two things under **Settings, Sign-in**, each saved on its own page:

- **Public address** (press **Set it**): the exact HTTPS address people use. Passkeys and Claude depend on it.
- **Trusted proxies** (under **For whoever runs the server**): the one address your proxy connects from, and the header it sets, usually `X-Forwarded-For` (`CF-Connecting-IP` for a Cloudflare tunnel). Until then everyone seems to share one address, and one person's failed sign-ins can block the rest for a minute. Never name a header the proxy passes on untouched: anyone could forge it.

Claude's upload links need no sign-in: the one-time link is the key. If your proxy asks for one, let only `POST /drop` through without it, and rate-limit that path there as well. The link's code comes in the `X-Upload-Token` header: keep it out of the proxy's logs.

What an upload cut off by a crash leaves behind is cleared when Archive next starts. If `docker logs` says `waiting copy too old`, restart Archive to clear it.

No HTTPS yet? Set up through a tunnel, `ssh -L 8080:localhost:8080 <host>`, at `http://localhost:8080`.

## Update

```sh
docker pull ghcr.io/rossetv/archive:latest
docker stop archive
docker rm archive
```

Then run the [install command](../README.md#install) again. Your data stays in the volume. Have free disk space of twice the size of `archive.db`. To stay on one build, use a dated tag such as `ghcr.io/rossetv/archive:YYYY.MM.DD`.

**Going back** needs a snapshot from before the update: an older version may not work with a database a newer one has changed. Only the last three nights are kept, so copy that one elsewhere first. [Restore it](backup.md#restore), but start the older image instead of the current one. What was added since is lost. Past the upgrade to attributes you need [the copy made before it](backup.md#going-back-past-the-attributes-upgrade): never start an older image on a database a newer one has written. From that upgrade on, Archive refuses to.

## Options

Everything else is set in the web app.

| Variable | Default | |
|---|---|---|
| `ARCHIVE_DATA` | `/data` | data folder |
| `ARCHIVE_ADDR` | `:8080` | listen address |
| `ARCHIVE_KEY` | `/data/archive.key` | [key file](backup.md#the-key-file) |
| `ARCHIVE_HANDOVER` | none | [apps Claude may copy documents to](#copy-to-another-app) |
| `ARCHIVE_PUBLIC_DOOR` | none | [socket for Claude's uploads](#separate-doors-for-uploads) |
| `ARCHIVE_APPS_DOOR` | none | [address for other apps' uploads](#separate-doors-for-uploads) |
| `ARCHIVE_UPLOAD_URL` | the public address's `/drop` | [where Claude's upload links point](#separate-doors-for-uploads) |
| `HTTPS_PROXY`, `NO_PROXY` | none | outgoing proxy for the AI and [email](email.md) |

For email, the outgoing proxy must allow `CONNECT` to your mailbox on port 993 (143 for STARTTLS) or, for Amazon SES, to `s3.<region>.amazonaws.com` on 443, and for confirmations to your sending server, usually on 465 or 587. If it does not, name that server in `NO_PROXY`.

## Separate doors for uploads

Without these settings, every upload by link arrives at `/drop` on the main port. Each one is optional.

```
ARCHIVE_PUBLIC_DOOR=unix:/door/public.sock
ARCHIVE_UPLOAD_URL=https://drop.example.test/archive
ARCHIVE_APPS_DOOR=192.0.2.10:8082
```

- `ARCHIVE_PUBLIC_DOOR` opens a unix socket that takes Claude's uploads and nothing else. Anyone who reaches the socket may connect, so let only Archive and your proxy into its folder.
- `ARCHIVE_UPLOAD_URL` is the HTTPS address Claude's links are made at. Your proxy passes it on as `POST /drop`, and on the socket names the sender's address in `X-Real-IP`.
- `ARCHIVE_APPS_DOOR` takes other apps' uploads, as `POST /drop` on one IP address of Archive's. The main port's `/drop` then takes Claude's links only, so have those apps send to this address.
- With a malformed value Archive does not start.

## Copy to another app

`ARCHIVE_HANDOVER` lists the apps Claude may [copy documents to](claude.md#copy-to-another-app), separated by commas. Each entry is the start of the app's links, `=`, and the address Archive sends the file to:

```
ARCHIVE_HANDOVER=https://budget.example.com/drop#=http://budget:8080/drop;jpeg=3200x3145728,https://mail.example.com/drop#=http://mail:8080/drop
```

- Archive sends to the second address directly, never through the proxy, with the public hostname as `Host`.
- `;jpeg=4096` sends a HEIC photo to that app as a JPEG of at most 4096 pixels a side. `;jpeg=3200x3145728` also keeps it within that many bytes. A photo of more than 25 megapixels is not converted.
- With a malformed entry Archive does not start.

## Scripts

Where an answer from the settings API has a `version`, send it back with your change. If someone changed the same thing meanwhile, yours is refused (409, `"stale": true`). Without a `version`, a change that would drop something is refused.
