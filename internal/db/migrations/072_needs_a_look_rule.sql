-- A doubt about one detail is asked on its own, so it no longer makes the whole
-- reading low. Only the wording the app shipped is replaced, not a household's own.
UPDATE classification_rules SET text = 'Needs a look: If the text is mostly unreadable, cut off or in a language you cannot read well, or you are unsure about the date, set the confidence to low and say in one sentence what is unclear. If you are unsure about another detail only, name it in doubts and leave the confidence as it is. Do not guess to look sure.'
WHERE text = 'Needs a look: If the text is mostly unreadable, cut off, in a language you cannot read well, or you are unsure about the type, sender or date, set the confidence to low and say in one sentence what is unclear. Do not guess to look sure.';
