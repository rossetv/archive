# Documents

## Add

Press **Upload** (**Add** on a phone), drop files on the page, [send them from Claude](claude.md#send-files), or forward them by email. PDF, JPEG, PNG and HEIC, up to 100 MB each. Uploads stop while the disk is nearly full (about 1 GB left). A PDF of more than 500 pages is kept but not read. One document gets at most 1,000 page pictures sent to the AI and 30 minutes of work on its pages; at either limit it names the pages it could not read, and **Retry now** on the document carries on with a new allowance.

On a phone, **Trash** and **Settings** are under your initials.

## Read

Scroll from the first page to the last. Press a page to enlarge it, and press it again to go back. The bar at the foot switches between **Pages** and **Text**.

To jump to a page, press the page number in the bar and type one, or use the line beside the page. On a phone, drag the handle that shows at the edge as you scroll through more than three pages. Left and Right move a page at a time. Opened from a search, the bar also steps through the matches, in the text.

The details are beside the page; on a phone, press the line under the title. Opened from a list, the arrows above the title, or N and P, go to the previous and next document. Reload, or come back with your browser's Back, and you are where you were.

## Check

When Archive is not sure, the document waits under **Needs a look**. Press **Review** and answer one question at a time. What you set by hand is never overwritten.

A document can name several people. Add or remove them on the document, or for a selection in the Library. Filtering by a person finds every document that names them.

Or open the document: its questions are with its details (on a phone, under the title, one at a time), and where Archive knows where it read an answer, a frame on the page shows it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/review-dark.webp">
  <img alt="Review shows the page with the sender marked, asks who it is from and offers the answers as buttons" src="images/review-light.webp">
</picture>

## Rules

To change how documents are filed, edit the plain-language rules in **Settings, Classification rules**. To say which collection they go to, edit the collection rules in **Settings, Collections**. The filing AI is told today's date (the server's), so a rule may speak of past or future dates.

When you save a plain-language rule, the AI checks whether filing can follow it. **Can't work** (red) or **Could be better** (amber) opens to the reason and, where it can, a suggested rule: press **Use this rule** and save, or **Keep mine**. A rule the AI has yet to judge says **Not checked yet**, or why its check failed, with **Try again**. Fixed collection rules, such as "email from this address", are not checked.

The check never blocks a save. It uses your own AI key and the model you chose for filing, and also runs on unchecked rules when you first open their page, and again after an update that changes what filing can do. It is an AI's judgement and can be wrong.

A new install's People rule lets a document name several people. An existing list is not changed: to get the new wording, choose it under **Put back a default**, then remove your old People rule, which otherwise wins.

## Find

Search looks for words. To search by meaning as well, so that "car insurance" finds a "motor policy", add an OpenAI key in **Settings, AI providers**: Anthropic alone gives word search only.

People see only the collections their group may see. Set that in **Settings, Users and groups**.

## Email

![An email is filed when your mail provider confirms the sender and the sender is on your list. Otherwise it is held under Activity for up to 30 days, where an admin files it once, allows the sender or discards it.](images/email.svg)

Set it up in **Settings, Email inbox**, with an IMAP mailbox and an app password. Gmail offers app passwords only once 2-Step Verification is on. Outlook.com and Microsoft 365 do not work: they need a sign-in Archive does not support.

## Delete

![A deleted document stays in the Trash for 30 days, then its file is set aside for 30 more, then it is gone. Delete for good and Empty Trash skip the first 30 days.](images/deleted.svg)

Deleting for good needs a passkey.
