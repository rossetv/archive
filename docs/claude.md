# Claude

![Ask: Claude searches Archive and answers with a link to the document. Send a file: Claude asks for a one-time link that takes that exact file, the upload beginning within 5 minutes, and Archive files it as yours.](images/claude.svg)

Claude can search, read, look at pages, edit, trash, put back and undo, and [copy a document to another app](#copy-to-another-app) that the server lists. It can search by and edit every [attribute](documents.md#attributes), list your accounts with their IDs and senders, and add, change, merge and delete attributes, and [fill one in on documents already filed](documents.md#documents-already-filed). It sees no values of an attribute that is off.

Changing an attribute needs the right to change settings, and deleting or merging one also needs you to see every collection. An app that cannot ask you is refused.

It cannot change users or other settings, empty the Trash or delete a document for good. It cannot answer [which of two scans to keep](documents.md#two-scans-of-one-paper), or undo a choice between them, yours or Archive's: that is done in Archive. While the question is open, it can't move either scan to the Trash, and afterwards it can't put back the one that wasn't kept. What it moves to the Trash is [deleted after 30 days](documents.md#delete), as yours is, unless somebody puts it back. It cannot unlock a [locked PDF](documents.md#locked-pdfs): you type its password in Archive, never in the chat.

## Connect

Your address must be public and HTTPS, because Claude connects from Anthropic's cloud. A LAN or VPN address will not work.

1. In Claude, open **Customize, Connectors**, press **+ Add**, then **Add custom connector**.
2. Enter `https://archive.example.com/mcp`, with your own hostname.
3. Press **Connect**, sign in to Archive and allow Claude.

On a Team or Enterprise plan an owner adds it first, under **Organization settings, Connectors**. Behind Cloudflare Access, set up [its three applications](cloudflare.md) first.

**Claude Code** on your own computer also needs a switch in Archive: **Settings, Claude**, under **For whoever runs the server**, **Allow Claude Code on the same computer**.

## Send files

Claude sends files from a sandbox that reaches only the hosts you allow. In Claude's **Settings, Capabilities** (on a Team or Enterprise plan, an owner's **Organization settings, Capabilities**):

1. Turn on **Code execution and file creation**.
2. Turn on **Allow network egress**.
3. Add `archive.example.com` under **Additional allowed domains**. If the server has an [address of its own for uploads](running.md#separate-doors-for-uploads), add that host instead.

Claude's link takes one exact file, once: Claude names its size and SHA-256 when it asks. The upload must begin within 5 minutes, and then has 30 seconds plus one for each 256 KiB (about 7 minutes for 100 MB). A link for another app to send with takes any one file, and its upload must begin within 15 minutes.

A file that is [already there](documents.md#add) is not added again, and Claude is told so. A second scan of a paper is added: Archive [keeps one of the two itself](documents.md#two-scans-of-one-paper), or waits for you to choose there.

A link allows 5 tries. Archive takes 8 uploads by link at once, 4 of them for one person. When it is busy or has no room, no try is used up and the same link works again shortly. Each person can have 50 unused links. **Settings, Log** shows links made and used, and uploads refused.

## Copy to another app

If the server [lists other apps](running.md#copy-to-another-app), Claude can copy a document's file straight to one of them without seeing it: you ask, Claude gets a one-time link from that app, and Archive sends the file there. You need the right to download the document. The file goes as it is, under the name it came in with (a HEIC photo may arrive as a JPEG). Claude is told the SHA-256 of the bytes sent, which an app that passes the file on may ask for.

Archive asks nothing. An app that would send the file on to a person asks you itself.

In Claude's app you may set **Copy a document to another app** to always allow for copies between your own apps. A link is checked against the listed apps, not against whose account made it, so do that only if you would let every account on those apps have your documents. **Settings, Log** shows each copy.

## Changes

In Claude's app you are asked first:

- before Claude adds, changes (turning on or off included), merges or deletes an attribute, or undoes such a change. You see the whole rule it wrote, or what your documents would lose;
- before it fills an attribute in on documents already filed. You see how many of your documents it would read, and the estimated cost or that it isn't known;
- before it merges or deletes a name in a list, such as a sender, a tag or an account, or renames one in a way that merges it;
- before it undoes a change it did not make for you;
- past 10 documents in a day since your last yes, counted apart for each of these: trashing, moving or putting back into a collection others read, and clearing or replacing a title, date or attribute value.

Where Claude renamed a value or retitled a document in the last day, or a change to a title was undone then, the question gives the earlier name too, unless a person has named it since.

Say no and nothing changes. If your app cannot ask, Claude goes ahead with what can be undone, except on attributes: there it is refused, and you make the change in Archive's **Settings, Filing**, where an attribute is called a detail. Undoing what it did not do for you, and moving or putting back past those 10, you also do in Archive.

A rule that Claude adds or changes is checked by the AI like one of yours, and Claude is told the verdict. It applies to documents filed from then on; to check the older ones, use the detail's page in **Filing**.

**Activity** shows what Claude changed, attributes included, as notes under **Changed**. **Everything lately** lists the changes by day, together with new documents; its **Changes** shows them alone. Changes Claude made for you in quick succession are one stack of notes, which says in one sentence what they did. **See changes** shows before and after, with one **Undo** for all of them and one for each. A change can be undone on its own, except putting back from the Trash. Accepting a document as right and reading it again are not listed. A fill is listed for administrators once it has changed something; undo it there, since Claude can't. **Show older** goes further back. Claude can undo its own changes, but bringing documents back where others read counts as a move, unless Claude trashed them within the last day and no user or group has changed since. If a name in a list, or the same setting of an attribute, was changed again later, undo that change first, as with a later merge or delete of the attribute; a merge of attributes waits only for a later merge or delete. Changes to an attribute can be undone for 30 days. The undo of a rename, merge or delete of a name in a list is final, like reading a document again.

In an hour, for each person, Claude can make 60 changes to attributes and renames, merges, deletes and undos in their lists, trash 200 documents, move or put back 200 and have 300 read again. Archive itself has no such limits.

Text from your documents reaches Claude marked as not to be trusted. That helps, but is no promise.

## Disconnect

**Settings, Claude** lists who is connected under **Who has it**, and **Disconnect** ends a connection at once, along with that person's unused upload links and uploads still being sent. Where several people share a connection, it asks whether to end it for one of them or for **Everybody**. Behind a gateway Archive cannot end one: remove Archive from Claude's connectors, and end the session at the gateway.
