-- Set at the bottom of the list, so that a household's own instruction about dates wins.
-- A full list is left alone, since a longer one could not be saved.
INSERT INTO classification_rules (position, text)
SELECT (SELECT coalesce(max(position), 0) + 1 FROM classification_rules),
    'Dates in text: Write a full date inside a title, a note or other text as YYYY-MM-DD, such as 2026-03-14. Leave a month or a year that stands alone as it is, such as March 2026.'
WHERE (SELECT count(*) FROM classification_rules) < 40;
