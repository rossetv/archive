//go:build dev

// Package seed fills a fresh data folder with a made-up household library so
// the app can be tried without real documents or AI keys. It is built only
// with the dev tag and never ships.
package seed

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/web"
)

// Output says how to sign in to the seeded install.
type Output struct {
	Email string
	// Cookie is a session to set in the browser, as name=value.
	Cookie string
}

type sender struct {
	name, doc, kind string
	tags            []string
}

var senders = []sender{
	{"Acme Energy", "Electricity statement", "Bill", []string{"utilities", "home"}},
	{"Globex Water", "Water bill", "Bill", []string{"utilities", "home"}},
	{"Initech Insurance", "Home insurance renewal", "Insurance", []string{"insurance", "home"}},
	{"Umbrella Bank", "Account statement", "Statement", []string{"banking"}},
	{"Hooli Mobile", "Phone invoice", "Invoice", []string{"utilities"}},
	{"Example Clinic", "Appointment letter", "Letter", []string{"health"}},
	{"Stark Motors", "Car service receipt", "Receipt", []string{"car"}},
	{"Wayne Tax Office", "Tax notice", "Notice", []string{"tax"}},
}

var people = []string{"Alex", "Sam"}

// textPDF is a one-page PDF showing the lines, with a correct xref table.
func textPDF(lines ...string) []byte {
	esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
	var body strings.Builder
	body.WriteString("BT /F1 16 Tf 50 740 Td 22 TL ")
	for _, l := range lines {
		fmt.Fprintf(&body, "(%s) Tj T* ", esc.Replace(l))
	}
	body.WriteString("ET")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", body.Len(), body.String()),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// Run seeds the install behind a. It refuses one that already has users.
func Run(ctx context.Context, a *app.App, _ app.Config) (Output, error) {
	var n int
	if err := a.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return Output{}, err
	}
	if n > 0 {
		return Output{}, errors.New("seed needs a fresh data folder: users already exist")
	}
	var home int64
	if err := a.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO collections (name) VALUES ('Household')`)
		if err != nil {
			return err
		}
		home, err = res.LastInsertId()
		return err
	}); err != nil {
		return Output{}, err
	}
	all := authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash | authz.Restore | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers
	alex, err := a.Auth.CreateUser(ctx, "alex@example.com", "Alex")
	if err != nil {
		return Output{}, err
	}
	sam, err := a.Auth.CreateUser(ctx, "sam@example.com", "Sam")
	if err != nil {
		return Output{}, err
	}
	admins, err := a.Auth.CreateGroup(ctx, auth.Group{Name: "Admins", Perms: all, AllCollections: true})
	if err != nil {
		return Output{}, err
	}
	members, err := a.Auth.CreateGroup(ctx, auth.Group{Name: "Members", Perms: authz.View | authz.Download | authz.Upload | authz.Edit, Collections: []int64{home}})
	if err != nil {
		return Output{}, err
	}
	if err := a.Auth.SetUserGroups(ctx, alex, []int64{admins}); err != nil {
		return Output{}, err
	}
	if err := a.Auth.SetUserGroups(ctx, sam, []int64{members}); err != nil {
		return Output{}, err
	}
	p, err := a.Auth.PrincipalFor(ctx, alex)
	if err != nil {
		return Output{}, err
	}

	start := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	for i := range 36 {
		s := senders[i%len(senders)]
		date := start.AddDate(0, i%24, (i*3)%20)
		title := fmt.Sprintf("%s %s", s.doc, date.Format("Jan 2006"))
		person := people[i%len(people)]
		pdf := textPDF(s.name, title, "Reference "+fmt.Sprint(1000+i), "Amount due: "+fmt.Sprintf("%d.%02d", 20+i*7, i*13%100), "Issued to "+person+" at 1 Example Street")
		res, err := a.Ingest.Ingest(ctx, p, ingest.Input{Reader: bytes.NewReader(pdf), Filename: fmt.Sprintf("scan%04d.pdf", i+1), Source: "upload", CollectionID: home})
		if err != nil {
			return Output{}, err
		}
		if err := finish(ctx, a, res.DocumentID, s, title, person, date, pdfText(s, title, i, person)); err != nil {
			return Output{}, err
		}
	}

	sess, err := a.Auth.CreateSession(ctx, alex, auth.KindNormal, "127.0.0.1", "seed", true)
	if err != nil {
		return Output{}, err
	}
	return Output{Email: "alex@example.com", Cookie: web.SessionCookie + "=" + sess}, nil
}

func pdfText(s sender, title string, i int, person string) string {
	return strings.Join([]string{s.name, title, fmt.Sprint("Reference ", 1000+i), "Issued to " + person + " at 1 Example Street"}, "\n")
}

// finish files a document as if the pipeline had read and classified it, and
// drops its queued jobs so the demo needs no AI key.
func finish(ctx context.Context, a *app.App, id int64, s sender, title, person string, date time.Time, text string) error {
	return a.DB.Write(ctx, func(tx *sql.Tx) error {
		ref := func(table, name string) (int64, error) {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+table+" (name) VALUES (?)", name); err != nil { //nolint:gosec // table names are literals below
				return 0, err
			}
			var rid int64
			err := tx.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE name = ?", name).Scan(&rid) //nolint:gosec // as above
			return rid, err
		}
		sid, err := ref("senders", s.name)
		if err != nil {
			return err
		}
		tid, err := ref("types", s.kind)
		if err != nil {
			return err
		}
		pid, err := ref("people", person)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET title = ?, doc_date = ?, sender_id = ?, type_id = ?,
			status = 'ready', step = '', reason = '', pages = 1, updated_at = ? WHERE id = ?`,
			title, date.Format("2006-01-02"), sid, tid, now, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, id, pid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE document_id = ?`, id); err != nil {
			return err
		}
		for _, t := range s.tags {
			tagID, err := ref("tags", t)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO document_tags (document_id, tag_id) VALUES (?, ?)`, id, tagID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, ?, 'layer')`, id, text); err != nil {
			return err
		}
		if err := search.IndexPages(ctx, tx, id, []search.PageText{{Page: 1, Text: text}}); err != nil {
			return err
		}
		return store.Reindex(ctx, tx, []int64{id})
	})
}
