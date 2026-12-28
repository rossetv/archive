package query

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/authz"
)

// PileMin is how many papers alike one person has to see for them to be a pile.
const PileMin = 3

// maxStem is beyond the stem of any title a key may hold.
const maxStem = 400

// Pile is the regular post of one sender and type with titles alike but for
// their date. The zero value holds nothing.
type Pile struct {
	Sender, Type int64
	Stem         string
}

// Key is the pile as an address names it. It holds no paper's ID, so it outlives
// any one paper.
func (p Pile) Key() string {
	return strconv.FormatInt(p.Sender, 10) + "." + strconv.FormatInt(p.Type, 10) + "." + p.Stem
}

// ParsePile reads a Key. A stem may hold dots, and one made before the rule for
// stems changed is brought up to it.
func ParsePile(key string) (Pile, error) {
	bad := errors.New("bad pile")
	part := strings.SplitN(key, ".", 3)
	if len(part) != 3 || part[2] == "" || utf8.RuneCountInString(part[2]) > maxStem {
		return Pile{}, bad
	}
	sender, err1 := strconv.ParseInt(part[0], 10, 64)
	typ, err2 := strconv.ParseInt(part[1], 10, 64)
	if err1 != nil || err2 != nil || sender <= 0 || typ <= 0 {
		return Pile{}, bad
	}
	return Pile{Sender: sender, Type: typ, Stem: alike.Stem(part[2])}, nil
}

func parsePiles(keys []string) ([]Pile, error) {
	if len(keys) > maxValues {
		return nil, errors.New("too many pile values")
	}
	var out []Pile
	for _, key := range keys {
		p, err := ParsePile(key)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// PileMember is the condition for a document (table alias alias) that may be
// part of a pile: read, and with a sender, a type and a title that says more
// than a date. Who may see it is for the caller's Where.
func PileMember(alias string) string {
	return alias + ".status <> 'processing' AND " + alias + ".sender_id IS NOT NULL AND " + alias + ".type_id IS NOT NULL AND " +
		alike.Function + "(" + alias + ".title) <> ''"
}

// Piled selects the ids of the documents that are in a pile, counted over all
// that p may see and nothing else: what p may not see makes no pile.
func Piled(p authz.Principal, which authz.Which) (string, []any) {
	visible, args := authz.Visible(p, "d", which)
	return "SELECT x.id FROM (SELECT d.id AS id, COUNT(*) OVER (PARTITION BY d.sender_id, d.type_id, " + alike.Function +
		"(d.title)) AS n FROM documents d WHERE " + visible + " AND " + PileMember("d") + ") x WHERE x.n >= " + strconv.Itoa(PileMin), args
}

// pilesSQL is the condition for documents that are in any of the piles.
func pilesSQL(alias string, piles []Pile) (string, []any) {
	var senders, args []any
	var either []string
	for _, p := range piles {
		senders = append(senders, p.Sender)
		either = append(either, "("+alias+".sender_id = ? AND "+alias+".type_id = ? AND "+alike.Function+"("+alias+".title) = ?)")
		args = append(args, p.Sender, p.Type, p.Stem)
	}
	// The senders alone let an index narrow what is stemmed.
	return alias + ".sender_id IN (" + marks(len(senders)) + ") AND " + PileMember(alias) + " AND (" + strings.Join(either, " OR ") + ")",
		append(senders, args...)
}
