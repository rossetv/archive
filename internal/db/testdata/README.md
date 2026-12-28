# before_attributes.db.gz

A small library at schema version 69, written by the code of commit `2a258ef`, for testing the
upgrade on real history and undo records. `dbtest.BeforeAttributes(t)` unpacks a copy.
Every name in it is made up.

## How it was made

The stand-in (`internal/devtools/standin`, `-docs 15`) was built at that commit with a throwaway
program added. It drove the web API as Alex, and the connector's tools over `/mcp` as Claude. Then
sessions, tokens, links, passkeys, stored keys, the key check, passwords and authenticator secrets
were removed, and the file written with `VACUUM INTO` and gzipped. Stored files are not included.

## Totals

58 documents (10 in Trash; 39, 58 and the trashed 51 are `needs_look`), 3 users
(Alex id 1, Sam, Robin), 6 collections, 276 history entries, 41 value changes, 82 document tags,
62 document people.

## Lists

`id name (documents, Trash included)`

- **Senders:** 1 Acme Energy (7), 2 Globex Water (7), 3 Initech Insurance (6), 4 Umbrella Bank (7),
  5 Hooli (5), 6 Example Clinic (4), 9 Soylent Foods Ltd (2), 10 Example Passport Office (2),
  11 The Very Long Named Mutual Friendly Society of Homeowners and Tenants (1),
  12 Beispiel & Söhne Büro (1), 13 O'Example Plumbing (3), 16 Wayne Revenue Office (5),
  17 Globex Energy (1)
- **Types:** 1 Bill (12), 2 Insurance policy (6), 3 Statement (12), 5 Letter (8), 6 Receipt (4),
  8 Certificate (5), 9 Contract (1), 11 Till receipt (1), 12 Appointment (1)
- **Tags:** 1 bills (17), 2 home (24), 3 insurance (7), 7 tax (8), 8 keep-forever (3), 9 warranty (5),
  10 kitchen (2), 11 2025 (1), 12 shared (1), 14 water (2), 15 paid (1), 16 tax-return (6),
  17 checked (1), 18 seen (3), 19 travel (0), 20 solar (1)
- **People:** 1 Alex (25), 2 Sam (28), 3 Robin Example (6), 5 Alex E (2), 6 Jo Example (1)

## Renames, merges and deletes (`value_changes`)

"Undone" means the change was taken back; the undo is a row of its own.

| ids | kind | change |
| --- | --- | --- |
| 1 | sender | rename Hooli Mobile to Hooli |
| 2, 3 | sender | rename Example Clinic to Example Medical Centre, undone |
| 4-6 | sender | Globex Water Ltd and Globex Waterworks merged into Globex Water, the second undone |
| 7-9 | sender | Wayne Revenue Office into Wayne Tax Office, undone, then Wayne Tax Office into Wayne Revenue Office |
| 10 | sender | delete Stark Motors |
| 11 | type | rename Insurance to Insurance policy |
| 12-14 | type | Car receipt and Till receipt merged into Receipt, the second undone |
| 15-17 | type | Invoice into Bill, undone, then Invoice into Statement |
| 18 | type | delete Notice |
| 19 | tag | rename utilities to bills |
| 20-22 | tag | power and water merged into bills, water undone |
| 23-25 | tag | car into tax, undone, then car into home |
| 26 | tag | delete health |
| 27-29 | person | Alexandra and Alex E merged into Alex, Alex E undone |
| 30-32 | person | Sam E into Sam, undone, then Sam E into Alex |
| 33 | person | rename Robin to Robin Example |
| 34 | person | delete Pat Example |
| 35-37 | tag, sender, tag | by Claude: rename reviewed to seen, merge Globex Waterworks into Globex Water, delete banking |
| 38-41 | all four | the highest id is merged away, then a new value gets the same id |

The reused ids:

| list | id | merged away | into | now |
| --- | --- | --- | --- | --- |
| senders | 17 | Umbrella Bank Ltd | Umbrella Bank | Globex Energy (document 8) |
| types | 12 | Phone bill | Letter | Appointment (document 6) |
| tags | 20 | gas | bills | solar (document 9) |
| people | 6 | Alexander | Alex | Jo Example (document 15) |

Person id 6 was also Sam E's and Pat Example's before.

At version 69, undoing every standing value change (23), newest first, and then every history entry
not yet undone, newest first, works for all but one history entry, which cannot be undone.

## Documents

- **Several at once** (history rows with a `batch`): tag tax-return on 1-6; person Sam on 7, 9, 11;
  type Statement on 19, 20; sender Umbrella Bank on 27, 28; tag home off 1-3; tag shared on 11, 12,
  undone. Documents 44-51 were put in Trash together.
- **By Claude** (`via_claude`): 25 edited (note, sender, tag checked, person Sam); tag reviewed on
  4, 8, 12; 36 moved to Trash; and the three value changes above.
- **Trash:** 29 (by hand, has a note), 36 (by Claude), 44-51.
- **Set by a person** (`set_by_person`; every document also has the collection bit, 128):

| field | set | set, then emptied |
| --- | --- | --- |
| sender | 14 | 30 |
| type | 21 | 31 |
| people | 22 | 32 |
| tags | 24 (paid) | 33 |
| note | 29 | 34 |

  Document 35 had a note saved and then undone from its history.
- **Review:** 56 was corrected (sender to Acme Energy) and confirmed, 57 accepted as it stood, 58
  still needs a look with a doubt about its sender.

## Rules

Eight filing rules. The **Senders** rule ends with an added sentence ("Write Globex Water, never
Globex."), the **Tags** default is deleted, the other six defaults are untouched, and one of the
household's own is added: "Identifiers: Keep each account identifier, such as AE-20417."

`rule_advice` has three rows: the changed Senders rule (works), the Identifiers rule (improve, kept)
and the rewrite suggested for it (works).
