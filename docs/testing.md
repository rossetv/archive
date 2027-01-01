# Testing in a browser

`test/browser` drives the pages in Chromium and WebKit, at laptop and phone size. It runs against a **stand-in**: a real Archive with made-up documents and people, and a fake AI, mailbox, Amazon S3, sending server and Cloudflare Access. Nothing leaves your machine.

```bash
make browser                                   # everything; needs Node
cd test/browser && npx playwright test library # one area, once installed
```

On Linux, run `npx playwright install-deps chromium webkit` in `test/browser` once, after `npm ci`.

## Use the stand-in by hand

```bash
go build -tags dev,nodynamic,wasm2go -o bin/standin ./internal/devtools/standin
bin/standin -data "$PWD/data/standin" -port 8181 -tls
```

When it prints `ready`, open `https://localhost:8182` and accept the certificate. `data/standin/standin.json` holds everyone's email, password and signed-in session, and the `control` address, which makes things happen:

```bash
CONTROL=$(jq -r .control data/standin/standin.json)
curl -d '{"user":"alex"}' "$CONTROL/totp"       # a sign-in code
curl -d '{}' "$CONTROL/mail"                    # an email with a document arrives
curl -d '{"mode":"doubt"}' "$CONTROL/ai"        # ok, slow, doubt, unreadable, error400, error500, badkey, hang
curl -d '{"offer":"ask"}' "$CONTROL/ai"         # change, merge, ask: how later checks settle the sample clash
curl -d '{"embed":"down"}' "$CONTROL/ai"       # ok, down, hang: search by meaning, apart from mode
curl "$CONTROL/embeds"                          # what was sent to be embedded one at a time, as a search is; POST empties it
curl -d '{"mode":"down"}' "$CONTROL/mailserver" # ok, down, badpassword
curl -d '{"kind":"invite"}' "$CONTROL/link"     # invite, recovery, passkey, setup
curl -d '{}' "$CONTROL/retry"                   # run waiting retries now
curl -d '{"files":["text-pdf","locked"]}' "$CONTROL/mail" # text-pdf, scan, photo, big, locked, locked-tide, word
curl -d '{"again":true}' "$CONTROL/mail"        # the last attachments again, in a new message
curl -d '{"mode":"denied"}' "$CONTROL/amazon"   # ok, badkey, badsecret, denied, nobucket, region, down, nodelete, page2
curl -d '{"mode":"badlogin"}' "$CONTROL/smtp"   # ok, badlogin, badsender, badrecipient, notverified, down
curl "$CONTROL/sent"                            # the confirmation emails sent
```

It starts with the mailbox saved and confirmation emails off. To try the Amazon inbox or the emails, type the `ses` or `smtp` values of `standin.json` in Settings. Once the Amazon inbox is saved, `/mail` puts the message in its bucket.

The locked PDFs open with `heron` or `tide`. `heron`: `password-protected.pdf` and `locked-heron-1.pdf` to `-3.pdf` among the data folder's samples, and the mail attachment `locked`. `tide`: `locked-tide-1.pdf` and `-2.pdf`, and the attachment `locked-tide`.

`bin/standin -h` lists its flags. With `-mode access` there is no sign-in page: send a person's `access_jwt` from `standin.json` as the header `Cf-Access-Jwt-Assertion`.

For sample data with [attributes](documents.md#attributes), add `-attributes settings` (Team and Club, two of the household's own, beside Account) or `-attributes library` (every ready-made attribute on). Give each its own `-data` folder.

For a household to look at Settings with, add `-board` to a `-data` folder of its own (not with `-attributes`, `-rules`, `-empty`, `-household`, `-few` or `-many`): five collections, Alex, Sam and Robin, someone invited, instructions, a letter that came by email and a newer one in Medical, which Sam can't see, and two changes by Claude.

For a household to look at Activity with, add `-desk` instead: the same, with eight papers that wait for an answer (two of several pages, with the answers on different ones), three held emails, papers over several days and changes of the last few days. Answer all eight papers to see it with only emails left. To watch a paper arrive, upload `samples/Scan 28 Dec.pdf` from the data folder while the AI is slow (`curl -d '{"mode":"slow"}' "$CONTROL/ai"`, and `{"mode":"ok"}` to let it finish). `curl -d '{"mode":"badpassword"}' "$CONTROL/mailserver"` makes the inbox fail and `curl -d '{}' "$CONTROL/mail"` brings an email. `-copies` is `-desk` plus some papers that are there twice, to be asked about which scan to keep. With `-keeps`, which brings `-copies`, the AI is certain about the two window scans, so Archive [keeps the better one itself](documents.md#two-scans-of-one-paper); the one it dropped is `window-first-scan.pdf` among the samples, to add again.

The made-up households are set to ask about or leave empty what the AI is unsure of. `-guess` keeps Archive's own default, [its best guess](documents.md#check). For a doubted or an unreadable paper, set the AI to `doubt` or `unreadable` and add a document.

For a household to look at the Library with, add one of these (none with `-attributes`, `-rules` or `-empty`; `-docs` is ignored). What is due and what came in this week is counted from the day the data is made, so start with a new `-data` folder when it has gone stale.

| Flag | Household |
|---|---|
| `-household` | 148 papers in five folders, with dates coming up and three questions. Robin may only view Household |
| `-few` | 20 papers in two folders, with two piles of alike papers |
| `-few -no-piles` | the same number, no three alike |
| `-many 10000` | that many papers, written straight into the database |

With `-household`, `-locked` adds 24 payslips that open with `heron` and 2 bank statements that open with `tide`, all waiting for their password.

To look at the Trash, add `-trash` to `-household` or `-many`. With `-household`, `-trash 11` adds the eleven papers the Trash page is designed with and throws them away, `-trash 8` all of today and `-trash 20` more spread over the thirty days. With `-many`, papers already there are thrown away (`-many 1200 -trash 1100`). The days left count from the day the data is made.

For instructions that clash, add `-rules` (not with `-attributes`): `change`, `merge` or `ask` (how the sample clash is settled), `same` (two that say the same), `three` (three in one clash) or `cantwork` (a clash with one that can't work).

To [go through filed documents](documents.md#documents-already-filed), start the stand-in with `-model gpt-6-luna`, which has a price, so costs show. `curl -d '{"batch":"hold"}' "$CONTROL/ai"` holds the half-price work: `go` (the default), `hold`, `refuse` (no half price), `toomany` or `lose` (the next reply is lost). `{"noanswer":4}` leaves the next 4 documents without an answer. It also refuses, on purpose, a made-up document whose `REF` number is a multiple of 19, so filling in the sample documents ends with a few that got no answer.

## Speed

The speed tests run in no GitHub job. Run them alone, on a quiet machine:

```bash
go test -tags perf -run Attribute -v ./internal/query  # the filters, with twelve attributes on 5,000 documents
go test -tags perf -run Perf -v ./test                 # lists, counts and search
go test -tags perf -run Perf -v ./internal/search      # a search, by its words and by meaning, on 5,000 documents
```

A list, a count or a search for rare words has to come within 250 ms; one for common words within 1 s in `./test`, and in `./internal/search` it is only printed.

To time the Library's screens and scrolling with 10,000 documents, beside another commit (`origin/main` if you name none), after `npm ci` in `test/browser`:

```bash
cd test/browser && node library-many.perf.js <commit>
```

## In CI

A merge into `main` goes straight to building the image when CI has already passed on the very same tree: the Go and browser tests are skipped, and `scripts/tested.mjs` says what it needs to be sure of that. A direct push, the weekly run, a run started by hand, and a merge that changes a file the Go caches are keyed on run everything.

GitHub runs the browser tests in several jobs for each browser and screen size. `test/browser/legs.js` shares the spec files out among them by how long each took, as `times.json` records it, and keeps files that start the same kind of stand-in together; a new file runs too. When one browser job takes clearly longer than the rest, run `node test/browser/times.js <run id> <run id>` with the ids of two or more green runs of pull requests, and commit the new `times.json`. Some of GitHub's machines are a third faster than others, and more than one run lets the script take that out. The script needs a recent [GitHub CLI](https://cli.github.com), signed in. How many jobs each browser and screen size gets is set by hand in `.github/workflows/ci.yml`.

Passing tests leave no trace, since recording one doubles what a test costs. When a job fails, its report on the run's page has what each failed test found on the page, and a trace from running those tests once more. The job stays red even if they pass then. On your own machine, add `--trace on`.

## Write a test

- One spec file per area.
- Change only documents the test added (`addDocument` in `support/documents.js`), or put them back.
- A test that changes shared settings asks for its own stand-in: see `support/fixtures.js`.
- Never sign out a seeded session. Later tests use it.
- A file with `test.describe.configure({ mode: 'parallel' })` runs its tests on several stand-ins, so none may count on what an earlier one changed.
- A new `@playwright/test` version needs the same version of the image in `.github/workflows/ci.yml`.
