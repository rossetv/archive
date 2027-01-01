package pipeline

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/classify"
)

// filed puts a filed paper of owner in the archive, the later the newer.
func (e *env) filed(t *testing.T, owner int64, sender, typ, title string) int64 {
	t.Helper()
	e.exec(t, `INSERT OR IGNORE INTO senders (name) VALUES (?)`, sender)
	e.exec(t, `INSERT OR IGNORE INTO types (name) VALUES (?)`, typ)
	e.exec(t, `INSERT INTO documents (collection_id, owner_id, sha256, source, title, status, sender_id, type_id, created_at, updated_at)
		SELECT ?, ?, printf('%064d', 1000 + COALESCE(MAX(id), 0)), 'upload', ?, 'ready',
			(SELECT id FROM senders WHERE name = ?), (SELECT id FROM types WHERE name = ?), 1, 1 FROM documents`, e.coll, owner, title, sender, typ)
	var id int64
	if err := e.db.R.QueryRow(`SELECT MAX(id) FROM documents`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// shownFor files a new paper of Alex's with this text, and returns the titles
// of the earlier papers the model was shown in any call that made.
func (e *env) shownFor(t *testing.T, text string) []string {
	t.Helper()
	before := e.asked()
	e.file(t, text)
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	var titles []string
	for _, input := range e.fake.classifyInputs[before:] {
		var messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal([]byte(input), &messages); err != nil {
			t.Fatal(err)
		}
		content := messages[len(messages)-1].Content
		document := content[len(content)-1].Text
		var sent struct {
			Pages   []struct{}         `json:"pages"`
			Earlier []classify.Earlier `json:"earlier_papers"`
		}
		if err := json.Unmarshal([]byte(document), &sent); err != nil || len(sent.Pages) == 0 {
			t.Fatalf("no document in %q: %v", document, err)
		}
		for _, paper := range sent.Earlier {
			if !slices.Contains(titles, paper.Title) {
				titles = append(titles, paper.Title)
			}
		}
	}
	return titles
}

func TestANewPaperIsShownTheNewestOfEachKindFromTheSenderItNames(t *testing.T) {
	e := newEnv(t, 0)
	e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Acme Energy yearly statement 2023")
	e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Acme Energy yearly statement 2024")
	e.filed(t, e.alex.UserID, "Acme Energy", "Letter", "Acme Energy price change")
	e.filed(t, e.alex.UserID, "Northwind", "Statement", "Northwind yearly statement 2024")
	e.filed(t, e.alex.UserID, "Nergy", "Letter", "Nergy, the end of a word")
	e.filed(t, e.alex.UserID, "Acm", "Letter", "Acm, the start of one")

	got := e.shownFor(t, "Your yearly statement for 2025 from ACME-Energy Ltd. Nothing is owed on it.")
	if want := []string{"Acme Energy yearly statement 2024", "Acme Energy price change"}; !sameTitles(got, want) {
		t.Errorf("shown %q, want %q", got, want)
	}
}

func TestPapersOnTheAccountANewOnePrintsAreShownThoughItDoesNotNameTheSender(t *testing.T) {
	e := newEnv(t, 0)
	e.on(t, "account", "about")
	e.account(t, "1234 5678")
	paper := e.filed(t, e.alex.UserID, "Globex Water", "Statement", "Globex Water yearly statement 2024")
	e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one) SELECT ?, attribute_id, value_id, 1 FROM attribute_ids`, paper)

	const text = "Yearly statement for the customer number 1234-5678. Nothing is owed on this one"
	want := "Globex Water yearly statement 2024"
	if got := e.shownFor(t, text+"."); !slices.Contains(got, want) {
		t.Errorf("shown %q, want %q among them", got, want)
	}
	// The first paper after the provider starts to refuse finds it out, and the
	// next is asked about without the added attributes from the start.
	e.fake.mu.Lock()
	e.fake.refuse = refusesAttributes
	e.fake.mu.Unlock()
	e.shownFor(t, text+" either.")
	if got := e.shownFor(t, text+", as before."); !slices.Contains(got, want) {
		t.Errorf("with the form refused, shown %q, want %q among them", got, want)
	}
}

func TestNoEarlierPaperIsShownThatTheOwnerMayNotSeeOrThatIsNotFiled(t *testing.T) {
	e := newEnv(t, 0)
	e.exec(t, `INSERT INTO users (email, name, created_at) VALUES ('sam@example.com', 'Sam', 1)`)
	sam := e.alex.UserID + 1
	e.filed(t, sam, "Acme Energy", "Letter", "Acme Energy letter to Sam")
	e.filed(t, e.alex.UserID, "Acme Energy", "Letter", "Acme Energy letter to Alex")
	gone := e.filed(t, e.alex.UserID, "Acme Energy", "Letter", "Acme Energy letter thrown away")
	e.exec(t, `UPDATE documents SET trashed_at = ? WHERE id = ?`, time.Now().Unix(), gone)
	copied := e.filed(t, e.alex.UserID, "Acme Energy", "Letter", "Acme Energy letter that may be a copy")
	e.exec(t, `UPDATE documents SET held = 1, status = 'needs_look', step = 'copy' WHERE id = ?`, copied)

	got := e.shownFor(t, "A letter from Acme Energy about the meter in the hall, which has to be read soon.")
	if want := []string{"Acme Energy letter to Alex"}; !slices.Equal(got, want) {
		t.Errorf("shown %q, want %q", got, want)
	}
}

func TestNoEarlierPaperWithAGuessedTitleSenderOrTypeIsShown(t *testing.T) {
	e := newEnv(t, 0)
	for _, key := range []string{"title", "sender", "type", "date"} {
		e.guessed(t, e.filed(t, e.alex.UserID, "Acme Energy", "Letter "+key, "Acme Energy letter, "+key+" guessed"), key)
	}

	got := e.shownFor(t, "A letter from Acme Energy about the meter in the hall, which has to be read soon.")
	if want := []string{"Acme Energy letter, date guessed"}; !slices.Equal(got, want) {
		t.Errorf("shown %q, want %q", got, want)
	}
}

func TestAPaperOnlyGuessedToBeOnTheAccountIsNotShownForIt(t *testing.T) {
	e := newEnv(t, 0)
	e.on(t, "account")
	e.account(t, "1234 5678")
	const sure, guess = "Globex Water yearly statement", "Globex Water price change"
	e.putOn(t, e.filed(t, e.alex.UserID, "Globex Water", "Statement", sure), "1234 5678")
	doc := e.filed(t, e.alex.UserID, "Globex Water", "Letter", guess)
	e.putOn(t, doc, "1234 5678")
	e.guessed(t, doc, "account")

	if got := e.shownFor(t, "Statement for the customer number 1234-5678. Nothing is owed on this one."); !slices.Equal(got, []string{sure}) {
		t.Errorf("shown %q, want %q alone", got, sure)
	}
}

func TestATitleWithAnAccountNumberIsShownOnlyToAPaperThatPrintsIt(t *testing.T) {
	const without = "A letter from Acme Energy about the meter in the hall, which has to be read soon."
	for name, c := range map[string]struct {
		id, title, with string
		also            func(e *env)
	}{
		"an account": {id: "1234 5678", title: "Acme Energy statement of 12345678", with: "account 1234-5678"},
		"a number too short to look for in a paper": {id: "48213", title: "Acme Energy statement of 48213", with: "account 48213"},
		"with Account turned off since": {id: "1234 5678", title: "Acme Energy statement of 12345678", with: "account 1234-5678",
			also: func(e *env) { e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = 'account'`) }},
		"with the form refused": {id: "1234 5678", title: "Acme Energy statement of 12345678", with: "account 1234-5678",
			also: func(e *env) { e.fake.refuse = refusesAttributes }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			e.on(t, "account", "about")
			e.account(t, c.id)
			e.filed(t, e.alex.UserID, "Acme Energy", "Statement", c.title)
			if c.also != nil {
				c.also(e)
			}
			if got := e.shownFor(t, without); len(got) != 0 {
				t.Errorf("a paper without the number was shown %q", got)
			}
			if got := e.shownFor(t, "A letter from Acme Energy about your "+c.with+" and what is still owed on it."); !slices.Contains(got, c.title) {
				t.Errorf("a paper with the number was shown %q, want %q among them", got, c.title)
			}
		})
	}
}

func TestASenderNamedInPassingLeavesRoomForTheOthers(t *testing.T) {
	e := newEnv(t, 0)
	e.filed(t, e.alex.UserID, "Acme Energy", "Letter", "Acme Energy meter reading")
	for i := range 2 * earlierPerSender {
		e.filed(t, e.alex.UserID, "Northwind", "Letter", fmt.Sprintf("Northwind offer %c", 'a'+i))
	}
	e.filed(t, e.alex.UserID, "Northwind", "Letter", "Northwind direct debit")
	e.filed(t, e.alex.UserID, "Northwind", "Letter", "Northwind offer z")

	got := e.shownFor(t, "To Northwind, by direct debit, from Acme Energy: the meter reading of this month is in.")
	if !slices.Contains(got, "Acme Energy meter reading") || len(got) != earlierPerSender+1 {
		t.Errorf("shown %q, want %d of Northwind and the one of Acme Energy", got, earlierPerSender)
	}
	if got[0] != "Northwind direct debit" {
		t.Errorf("shown first %q, want the one whose words the paper has", got[0])
	}
}

func TestTheLikeliestPapersAreShownWhereThereIsNoRoomForAll(t *testing.T) {
	var kinds []*kind
	add := func(title string, place, papers, strange int, onAccount bool) {
		kinds = append(kinds, &kind{newest: classify.Earlier{Sender: fmt.Sprint(place), Title: title}, place: place, papers: papers, strange: strange, onAccount: onAccount})
	}
	for place := range earlierMax {
		add("filler", 10+place, 1, 0, false)
	}
	add("one of its words is missing", 5, 9, 1, false)
	add("one paper", 5, 1, 0, false)
	add("two papers", 5, 2, 0, false)
	add("its sender is named first", 1, 1, 3, false)
	add("on the account", 99, 1, 3, true)

	var got []string
	for _, paper := range mostLikely(kinds) {
		got = append(got, paper.Title)
	}
	want := []string{"on the account", "its sender is named first", "two papers", "one paper", "one of its words is missing", "filler"}
	if len(got) != earlierMax || !slices.Equal(got[:len(want)], want) {
		t.Errorf("%d shown, %q, want %d that start with %q", len(got), got, earlierMax, want)
	}
}

func sameTitles(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
