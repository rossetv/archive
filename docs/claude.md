# Claude

![Ask: Claude searches Archive and answers with a link to the document. Send a file: Claude asks for a one-time link that takes one file for about 15 minutes, and Archive files it as yours.](images/claude.svg)

Claude can search, read, look at pages, edit, tag, trash, restore and undo, and [copy a document to another app](#copy-to-another-app) that the server lists. It cannot change settings or users, empty the Trash or delete a document for good. A document can name several people: Claude sees them all, and can add or remove them.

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

## Copy to another app

If the server [lists other apps](running.md#copy-to-another-app), Claude can copy a document's file straight to one of them without seeing it: you ask, Claude gets a one-time link from that app, and Archive sends the file there. You need the right to download the document. The file goes as it is, under the name it came in with (a HEIC photo may arrive as a JPEG).

Archive asks nothing. An app that would send the file on to a person asks you itself.

In Claude's app you may set **Copy a document to another app** to always allow for copies between your own apps. A link is checked against the listed apps, not against whose account made it, so do that only if you would let every account on those apps have your documents. **Settings, Security log** shows each copy.

## Changes

In Claude's app you are asked first:

- before Claude merges or deletes a sender, type, tag or person, or renames one in a way that merges it;
- before it undoes a change it did not make for you;
- past 10 documents in a day since your last yes, counted apart for each of these: trashing, moving or restoring into a collection others read, and clearing or replacing a title, date, note, tag, sender, type or person.

Where Claude renamed a value or retitled a document in the last day, or a change to a title was undone then, the question gives the earlier name too, unless a person has named it since.

Say no and nothing changes. If your app cannot ask, Claude goes ahead with what can be undone. Undoing what it did not do for you, and moves and restores past those 10, you do in Archive.

**Activity** lists what Claude changed, with Undo except on restores from the Trash. Accepting a document as right and reading it again are not listed. Edits of one document’s details have their own list. Each list opens with up to five changes from the last 7 days; the rest stay under **Older**. Claude can undo its own changes, but bringing documents back where others read counts as a move, unless Claude trashed them within the last day and no user or group has changed since. If a list value was changed again later, undo that change first. The undo of a rename, merge or delete is final, like reading a document again.

In an hour, for each person, Claude can make 60 renames, merges, deletes and undos of them, trash 200 documents, move or restore 200 and have 300 read again. Archive itself has no such limits.

Text from your documents reaches Claude marked as not to be trusted. That helps, but is no promise.

## Disconnect

**Settings, Claude connector** lists who is connected and ends a connection at once, along with that person's unused upload links and uploads still being sent. Behind a gateway Archive cannot end one: remove Archive from Claude's connectors, and end the session at the gateway.
