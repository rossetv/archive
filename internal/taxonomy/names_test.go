package taxonomy_test

import (
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

var editor = authz.Principal{UserID: 1, Perms: authz.View | authz.Edit | authz.ManageSettings, AllCollections: true}

func names(vs []taxonomy.Value) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Name)
	}
	return out
}

func TestSuggestionsIgnoreAccentsAndStayScoped(t *testing.T) {
	s, d := setup(t)
	for _, q := range []string{
		`UPDATE senders SET name = 'Águas do Porto' WHERE id = 1`,
		`UPDATE senders SET name = 'Aguas de Sam' WHERE id = 2`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string][]string{
		"aguas":  {"Águas do Porto"},
		"ÁGUAS":  {"Águas do Porto"},
		"do pór": {"Águas do Porto"},
		"%":      nil,
	} {
		got, err := s.Values(ctx, homeGuy, taxonomy.Sender, q, 5)
		if err != nil || !slices.Equal(names(got), want) {
			t.Errorf("%q: got %v %v want %v", q, names(got), err, want)
		}
	}
	got, err := s.Values(ctx, admin, taxonomy.Sender, "aguas", 1)
	if err != nil || !slices.Equal(names(got), []string{"Águas do Porto"}) {
		t.Errorf("limit: %v %v", names(got), err)
	}
}

func TestValuesAreListedIgnoringAccentsAndReadingNumbers(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`INSERT INTO tags (id, name) VALUES (10, 'Zoo'), (11, 'Água'), (12, 'flat 10'), (13, 'flat 2')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx, admin, taxonomy.Tag)
	want := []string{"bills", "tax", "Água", "flat 2", "flat 10", "Zoo"}
	if err != nil || !slices.Equal(names(got), want) {
		t.Errorf("got %v %v want %v", names(got), err, want)
	}
}

func TestARenamedValueIsKeptAsOneCleanLine(t *testing.T) {
	s, d := setup(t)
	if _, _, err := s.Rename(ctx, admin, taxonomy.Sender, 1, " Acme\n\u202eEnergy\x00 "); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := d.R.QueryRow(`SELECT name FROM senders WHERE id = 1`).Scan(&name); err != nil || name != "Acme Energy" {
		t.Errorf("name = %q, %v", name, err)
	}
}
