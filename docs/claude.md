# Connecting Claude

Archive serves an MCP server at `https://archive.example.com/mcp`. Claude acts as the signed-in user, with that user's permissions and collections. Claude can search (sorted by date for keyword searches), read (starting at a given page if asked), look at a page as a picture, edit, tag, re-read, trash and restore documents, say that one which needs a look is right, list the Trash, and undo a change or a whole bulk change ("undo that"). Its answers link to each document in the web app, once Archive's public address is set. It cannot change settings, users or collections, read a saved key, empty the Trash or delete for good.

## Add the connector

Claude connects from Anthropic's cloud, so the address must be public HTTPS. A LAN or VPN address, or `localhost`, will not connect; Claude Code on the same computer is the exception (below).

In Claude, open Customize, then Connectors, choose **+ Add**, then **Add custom connector**, and give it the address above. Then choose **Connect** and sign in when asked. Settings, Claude connector in Archive lists every step.

- Archive's own sign-in: Archive is its own OAuth server. It accepts only Claude's own callback addresses by default (`https://claude.ai/api/mcp/auth_callback` and `https://claude.com/api/mcp/auth_callback`), and nothing else. A `http://localhost` or `http://127.0.0.1` callback (Claude Code on the same computer) is refused until you turn on Settings › Claude connector › "Claude Code on this computer". Approve the consent screen.
- A gateway in front of Archive: Claude signs in through Access's OAuth for the MCP application. See [cloudflare.md](cloudflare.md).

## Who is connected, and disconnecting

Settings, Claude connector names who has connected, since when and when Claude last came for them; Your account shows your own. With Archive's own sign-in, Disconnect ends a connection at once. Behind a gateway Archive cannot end one: remove Archive from Claude's connectors, and end the session at the gateway. Archive is not told, so the person stays listed with the date Claude last used it, until the sign-in mode changes or they are disabled or removed.

## Uploading from Claude

When you attach a file and ask Claude to add it, Claude asks Archive for a one-time upload link and sends the file from its code sandbox to `https://archive.example.com/drop/<token>`. The document is filed as you, in the collection you name if you name one. The link works once, for one file, for about 15 minutes. Filing carries on after the upload, so the title and status can still change for a little while.

The sandbox can only reach hosts on an allow list. In Claude, open Settings, then Capabilities:

1. Turn on **Code execution and file creation** (also called **Create and edit files**).
2. Turn on **Allow network egress**.
3. Add `archive.example.com` under **Additional allowed domains**.

On a Team or Enterprise plan an owner does this under Organization settings, Capabilities. Claude's menus change now and then: search its settings for "allowed domains".

Behind Cloudflare Access `/drop/*` also needs its own Access Bypass application.

## Other ways in

- Web app: Upload button or drag and drop (PDF, JPEG, PNG, HEIC, up to 100 MB each).
- Email: set up one IMAP mailbox in Settings, Email inbox. Add the sender addresses allowed in and the Archive user each one belongs to. Mail from anyone else is held under Activity for an admin to accept or drop.
