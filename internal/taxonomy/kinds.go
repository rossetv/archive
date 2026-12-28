package taxonomy

import (
	"context"
	"strconv"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

// kindInfo is an attribute that keeps a list, and where its values are written.
type kindInfo struct {
	attributes.Attribute
	source attributes.Source // where its values and links are read
	table  string            // where its values are written
	col    string            // documents column, for sender and type
	// join, joinCol and joinAlso are the table of its links, the column there
	// that names a value and a condition narrowing it to this attribute.
	join, joinCol, joinAlso string
	bit                     classify.Field // of set_by_person; 0 for an added one
}

func (k kindInfo) account() bool { return k.Kind == attributes.ID }
func (k kindInfo) several() bool { return k.Kind == attributes.Several }

// added reports whether it keeps its values in the tables of added attributes.
func (k kindInfo) added() bool { return k.table == "attribute_values" }

// field is what history calls it.
func (k kindInfo) field() string { return attributes.HistoryField(k.Key) }

func info(a attributes.Attribute) kindInfo {
	k := kindInfo{Attribute: a, source: a.Source(), table: "attribute_values", join: "document_values",
		joinCol: "value_id", joinAlso: "attribute_id = " + strconv.FormatInt(a.ID, 10)}
	switch a.Builtin {
	case Sender:
		k.table, k.col, k.bit = "senders", "sender_id", classify.FieldSender
	case Type:
		k.table, k.col, k.bit = "types", "type_id", classify.FieldType
	case Person:
		k.table, k.join, k.joinCol, k.joinAlso, k.bit = "people", "document_people", "person_id", "1", classify.FieldPerson
	case Tag:
		k.table, k.join, k.joinCol, k.joinAlso, k.bit = "tags", "document_tags", "tag_id", "1", classify.FieldTags
	}
	return k
}

// find is the list attribute with the key, deleted or not.
func find(ctx context.Context, q db.Queryer, key string) (kindInfo, error) {
	set, err := attributes.Load(ctx, q)
	if err != nil {
		return kindInfo{}, err
	}
	a, ok := set.ByKey(key)
	if !ok || a.Source() == (attributes.Source{}) {
		return kindInfo{}, ErrBadKind
	}
	return info(a), nil
}

// lookup is find for work on values, which a deleted attribute takes none of.
func lookup(ctx context.Context, q db.Queryer, key string) (kindInfo, error) {
	k, err := find(ctx, q, key)
	if err == nil && k.DeletedAt != 0 {
		return kindInfo{}, ErrBadKind
	}
	return k, err
}
