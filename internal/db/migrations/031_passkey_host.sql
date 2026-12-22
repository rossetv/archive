-- A passkey works only at the host name it was made for; '' means unknown. Existing ones were made for the saved public address.
ALTER TABLE passkeys ADD COLUMN host TEXT NOT NULL DEFAULT '';
UPDATE passkeys SET host = COALESCE((
    SELECT lower(CASE WHEN instr(a, ':') > 0 THEN substr(a, 1, instr(a, ':') - 1) ELSE a END)
    FROM (SELECT substr(v, instr(v, '://') + 3) AS a
          FROM (SELECT json_extract(value, '$') AS v FROM settings WHERE key = 'public_url')
          WHERE instr(v, '://') > 0)), '');
