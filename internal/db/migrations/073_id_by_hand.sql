-- An ID a person typed in Settings, which the undo of a document's change leaves there.
ALTER TABLE attribute_ids ADD COLUMN by_hand INTEGER NOT NULL DEFAULT 0;
