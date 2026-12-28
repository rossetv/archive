-- The documents a running fill has done, so that it can say how far it is.
CREATE TABLE attribute_filled (
    attribute_id INTEGER NOT NULL REFERENCES attributes(id),
    document_id  INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    PRIMARY KEY (attribute_id, document_id)
) WITHOUT ROWID;
CREATE INDEX attribute_filled_document ON attribute_filled(document_id);
