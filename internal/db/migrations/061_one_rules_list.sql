-- The rules that ship with the app join the household's own, as ordinary rules ahead of them.
DELETE FROM classification_rules WHERE trim(text, char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288)) = '';

WITH defaults (n, id, text) AS (VALUES
    (0, 'dates', 'Document date: Use the date the document is about, not the date it was scanned or received: an invoice date, a statement date, the day a letter was written, the date of an event. Prefer a date printed on the document over one in a footer or a stamp. Write it as YYYY-MM-DD. If only a month or year is shown, use the first day of it. If no date can be found, leave the date empty.'),
    (1, 'document-types', 'Document types: Pick one type that says what kind of document it is, in one or two words, such as Invoice, Receipt, Bank statement, Payslip, Contract, Letter, Certificate, Insurance policy, Tax return, Medical report, Manual, Warranty or Ticket. Reuse an existing type when one fits, with the same spelling and capital letters.'),
    (2, 'money', 'Money: When a title or note mentions an amount, keep the currency symbol or code the document uses and its own number format. Never convert currencies, never add up totals the document does not print, and never guess a missing amount.'),
    (3, 'needs-a-look', 'Needs a look: If the text is mostly unreadable, cut off, in a language you cannot read well, or you are unsure about the type, sender or date, set the confidence to low and say in one sentence what is unclear. Do not guess to look sure.'),
    (4, 'people', 'People: The person is the individual the document is mainly about or issued to, such as the policy holder, the patient or the employee. Reuse an existing person when the name matches. Leave it empty for documents about a household or a company, or when no one is named.'),
    (5, 'senders', 'Senders: The sender is the organisation or person that issued the document, not the one it is addressed to. Use the short everyday name of an organisation ("Acme Energy", not "Acme Energy Holdings Ltd"). Reuse an existing sender when it is the same organisation, even if the document spells it differently.'),
    (6, 'tags', 'Tags: Add a few tags, usually two to five, for subjects a person might browse by, such as Utilities, Tax, Health, Car, Home or Travel. Reuse existing tags before creating a new one, and do not repeat the type or the sender as a tag.'),
    (7, 'titles', 'Titles: Give each document a short plain title a person would search for: what it is and who it is from, such as "Electricity bill March" or "Car insurance renewal". No file extensions, no reference numbers unless they are the only thing that tells two documents apart, and no all-capital text.')
)
INSERT INTO classification_rules (position, text)
-- Below the lowest position, so no row of the household's is touched.
SELECT (SELECT coalesce(min(position), 0) FROM classification_rules) - 8 + n, text
FROM defaults
WHERE id NOT IN (SELECT id FROM builtin_rules WHERE enabled = 0)
ORDER BY n;

DROP TABLE builtin_rules;
ALTER TABLE classification_rules DROP COLUMN enabled;
