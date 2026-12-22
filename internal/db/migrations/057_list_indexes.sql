-- Holds every column the filter counts read, so they need not open the rows. It
-- takes the place of documents_scope.
CREATE INDEX documents_facets ON documents(trashed_at, status, collection_id, type_id, person_id, sender_id, doc_date, owner_id, awaiting_rules, created_at);
DROP INDEX documents_scope;

-- One for each order of the list; the expressions are those of query.KeyExpr.
-- created_at is wrapped so that only the list takes this order from it: the
-- arrivals, which order by the bare column, keep to the status index.
CREATE INDEX documents_newest ON documents(trashed_at, COALESCE(doc_date, ''));
CREATE INDEX documents_oldest ON documents(trashed_at, COALESCE(doc_date, '9999-99-99'));
CREATE INDEX documents_added ON documents(trashed_at, COALESCE(created_at, 0));
