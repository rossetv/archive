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

Or open the document: its questions are with its details (on a phone, under the title, one at a time), and where Archive knows where it read an answer, a frame on the page shows it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/review-dark.webp">
  <img alt="Review shows the page with the sender marked, asks who it is from and offers the answers as buttons" src="images/review-light.webp">
</picture>

## Attributes

Every document has a title, a date and a collection. Everything else is an attribute that you choose, during setup or later in **Settings, Attributes**.

| Ready-made | |
|---|---|
| On in a new install | Sender, Type, People, Tags, Note |
| Off until you turn them on | Account, Amount, Due, Expires, About (the car, the flat), Number (such as an invoice number) |

**Make your own** with **New attribute**: a name, what goes in it and a rule in plain words, such as "The team or club a document is about." What goes in it is one name from a list, several names, an ID that comes back, free text, a date or an amount, and cannot be changed later.

On an attribute's own page you can:

- rename it and reword its rule, ready-made ones included;
- limit it to some collections, under **Where it applies**. The AI fills it in only there;
- choose **Ask me**, so that a document waits under **Needs a look** when the AI is unsure, or **Leave it empty**;
- rename, merge and delete the names in its list. Archive remembers a merged or renamed name, so you do not merge it twice;
- merge it into another attribute of the same kind that is on (one name can also go into several names).

On these pages, deleting and merging, names included, need you to see every collection.

Turning an attribute off hides its values and keeps them for when you turn it on again. At most twelve can be on, since each one costs AI tokens on every document.

Deleting or merging an attribute shows first what your documents lose. You can undo it in **Activity** for 30 days. After that, a deleted ready-made attribute can be brought back, empty, with **Put back a default**.

The Library filters by lists, accounts, dates and amounts; search finds free text. Beside Sender, Type and People, one more attribute can show on each row (**Show on rows**; Amount does at first).

To change several documents at once, select them in the Library and press **Details** (Tags has its own button). Every attribute but Note can be changed this way: one that holds a single value is set or cleared, and one that holds several names has a name added or removed. All the documents get the same value; an amount typed without a currency takes the one those documents already share, else, where none has an amount, the one you use most. Where they use different currencies, type one with the amount. Where an attribute does not apply to a document’s collection and the document has no value for it, nothing is put on that document.

### Older documents

A new attribute starts with the documents filed from then on. To fill in those you already have, choose **Fill in older documents** on its page. It asks your AI provider once for each document, on your key, in the background. It fills only empty values, leaves alone what you set by hand, and asks no questions: where the AI is unsure, the value stays empty.

### Accounts

Turn on **Account**, and the letters a provider sends about one account come together, as `Acme Energy · 1234 5678`. **See all** on a document opens them.

- Spaces, dashes, dots and capitals make no difference: `1234-5678` is the same ID.
- An account is named after its sender until you give it a name of your own.
- When the AI cannot tell which account a letter is for, say because it prints two numbers, you are asked. Answer **Both, it is one account** and either number finds it from then on.
- A new ID is kept only if the document prints it. A known ID goes to the AI provider only with a document that prints it, unless you also wrote it into a rule or kept it as a name in another list.
- An account has a wrong ID? On **Account**'s page, press the line of its IDs and remove it, after adding the right one if it is the only one (you need to see every collection). Documents that print it move to an account of their own; merge the two to go back.

### Limits

- On scans and photos, Archive draws no frame around the ID it read.
- A scanner's PDF with its own text layer counts as digital: a misread ID becomes a new account without a question. Merge the two.
- If a provider's letters all print two numbers, filling in older documents leaves Account empty on them until you answer for one in **Review**. Then run it again.
- Amounts are not converted between currencies: filtering from 50 to 200 compares the figures.

## Rules

Each attribute's rule is on its own page. Rules that span several are plain-language rules in **Settings, Classification rules**; where one of those disagrees with an attribute's rule, it wins. To say which collection documents go to, edit the collection rules in **Settings, Collections**. The filing AI is told today's date (the server's), so a rule may speak of past or future dates.

When you save a plain-language rule, an attribute's included, the AI checks whether filing can follow it. **Can't work** (red) or **Could be better** (amber) opens to the reason and, where it can, a suggested rule: press **Use this rule** and save, or **Keep mine**. A rule the AI has yet to judge says **Not checked yet**, or why its check failed, with **Try again**. Fixed collection rules, such as "email from this address", are not checked.

The check never blocks a save. It uses your own AI key and the model you chose for filing, and also runs on unchecked rules when you first open their page, again after an update that changes what filing can do, and, for classification rules that did not pass, after you turn an attribute on or off or add one. It is an AI's judgement and can be wrong.

## Find

Search looks for words. To search by meaning as well, so that "car insurance" finds a "motor policy", add an OpenAI key in **Settings, AI providers**: Anthropic alone gives word search only.

People see only the collections their group may see. Set that in **Settings, Users and groups**.

## Email

![An email is filed when your mail provider confirms the sender and the sender is on your list. Otherwise it is held under Activity for up to 30 days, where an admin files it once, allows the sender or discards it.](images/email.svg)

Set it up in **Settings, Email inbox**, with an IMAP mailbox and an app password. Gmail offers app passwords only once 2-Step Verification is on. Outlook.com and Microsoft 365 do not work: they need a sign-in Archive does not support.

## Delete

![A deleted document stays in the Trash for 30 days, then its file is set aside for 30 more, then it is gone. Delete for good and Empty Trash skip the first 30 days.](images/deleted.svg)

Deleting for good needs a passkey.
