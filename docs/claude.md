# Claude

![Ask: Claude searches Archive and answers with a link to the document. Send a file: Claude asks for a one-time link that takes one file for about 15 minutes, and Archive files it as yours.](images/claude.svg)

Claude can search, read, look at pages, edit, tag, trash, restore and undo. It cannot change settings or users, empty the Trash or delete a document for good.

## Connect

Your address must be public and HTTPS, because Claude connects from Anthropic's cloud. A LAN or VPN address will not work.

1. In Claude, open **Customize, Connectors**, press **+ Add**, then **Add custom connector**.
2. Enter `https://archive.example.com/mcp`, with your own hostname.
3. Press **Connect**, sign in to Archive and allow Claude.

On a Team or Enterprise plan an owner adds it first, under **Organization settings, Connectors**. Behind Cloudflare Access, set up [its three applications](cloudflare.md) first.

**Claude Code** on your own computer also needs the switch in Archive's **Settings, Claude connector**.

## Send files

Claude sends files from a sandbox that reaches only the hosts you allow. In Claude's **Settings, Capabilities** (on a Team or Enterprise plan, an owner's **Organization settings, Capabilities**):

1. Turn on **Code execution and file creation**.
2. Turn on **Allow network egress**.
3. Add `archive.example.com` under **Additional allowed domains**.

Each link takes one file and has to be used within about 15 minutes. An upload must finish within 10 minutes, and a link allows 5 tries. Archive takes 8 uploads by link at once (when busy, the same link works again shortly) and each person can have 50 unused links. **Settings, Security log** shows links made and used, and uploads refused.

## Changes

In Claude's app you are asked first:

- before Claude merges or deletes a sender, type, tag or person, or renames one in a way that merges it;
- once it has trashed, or moved or restored into a collection others read, more than 10 documents since you last said yes, counted over the last 24 hours.

Say no and nothing changes. If your app cannot ask, the changes go ahead, since they can be undone, except moves and restores past those 10 into a collection others read: do those in Archive.

**Activity** lists what Claude changed, restores from the Trash included, with Undo. Edits of one document’s details have a list of their own, so that they never push a merge, a move, a trashing or a bulk edit out of sight. A rename, merge or delete can also be undone by asking Claude. If that value was changed again later, undo the later change first. An undo cannot be undone, and neither can reading a document again.

In an hour, for each person, Claude can make 60 renames, merges, deletes and undos of them, trash 200 documents, move or restore 200 and have 300 read again. Archive itself has no such limits.

Text from your documents reaches Claude marked as not to be trusted. That helps, but is no promise.

## Disconnect

**Settings, Claude connector** lists who is connected and ends a connection at once, along with that person's unused upload links and uploads still being sent. Behind a gateway Archive cannot end one: remove Archive from Claude's connectors, and end the session at the gateway.
