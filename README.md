# Archive

A self-hosted home for your letters, bills and receipts. It reads each one, files it, and finds it again for you, in the web app or through Claude.

![One electricity bill arrives by email, upload or Claude. Archive reads it, with AI if it is a scan, files it with a title, date, collection and the attributes you choose, such as an account and an amount. Where it is unsure it files its best guess, and it asks only when it has to, such as when it is unsure which of two ways to read a date. Then you search for it or ask Claude.](docs/images/how-it-works.svg)

## Install

1. Start it:

   ```sh
   docker run -d --name archive --restart unless-stopped \
     -p 8080:8080 -v archive-data:/data \
     ghcr.io/rossetv/archive:latest
   ```

2. Put HTTPS in front of it, at a hostname of your own. [Caddy and nginx examples](docs/running.md#https).
3. Run `docker logs archive` and find the one-time setup link. Swap its `http://localhost:8080` for your HTTPS address and open it.

Setup makes you the admin, then asks how people sign in, for an Anthropic or OpenAI key, and which [attributes](docs/documents.md#attributes) the AI should fill in.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/library-dark.webp">
  <img alt="The Library as a desk: a tray with the papers just in and a question on a note about one of them, dates coming up, folders, faces and a search field at the foot" src="docs/images/library-light.webp">
</picture>

## Guides

| I want to | Read |
|---|---|
| add, check, find and delete documents | [Documents](docs/documents.md) |
| send documents in by email, and be told when they are filed | [Email](docs/email.md) |
| ask Claude about my documents | [Claude](docs/claude.md) |
| set up HTTPS, update, or change how it runs | [Running](docs/running.md) |
| back up, restore or move to another machine | [Backup](docs/backup.md) |
| get back in | [Locked out](docs/locked-out.md) |
| put Cloudflare Access in front | [Cloudflare](docs/cloudflare.md) |
| change the code | [Contributing](CONTRIBUTING.md) |
| report a vulnerability | [Security](SECURITY.md) |

## What leaves your server

Scanned or written-on pages, [two scans of one paper](docs/documents.md#two-scans-of-one-paper) and the text of your documents go to the AI provider whose key you add, and to Claude if you connect it. With an OpenAI key, [what you search for](docs/documents.md#find) goes to OpenAI too. A document's file goes to another app only if you [list that app](docs/running.md#copy-to-another-app) and Claude is asked to copy it there. If you turn on [confirmation emails](docs/email.md#confirmation-emails), document titles and file names go through your sending provider.

Licence: [GPL-3.0](LICENSE).
