package unlock

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/store"
)

type remembered struct {
	id       int64
	password string
}

// remembered is the passwords of user, latest used first. One sealed under a key
// since lost is passed over.
func (s *Service) remembered(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, user int64) ([]remembered, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, ciphertext FROM pdf_passwords WHERE user_id = ? ORDER BY last_opened_at DESC, id DESC`, user)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var all []remembered
	for rows.Next() {
		var r remembered
		var sealed []byte
		if err := rows.Scan(&r.id, &sealed); err != nil {
			return nil, err
		}
		var ok bool
		if r.password, ok = s.Secrets.Open(secrets.PDFPassword, strconv.FormatInt(user, 10), sealed); ok {
			all = append(all, r)
		}
	}
	return all, rows.Err()
}

// remember is the id of the user's entry for password, made if there is none.
func (s *Service) remember(ctx context.Context, tx *sql.Tx, user int64, password string) (int64, error) {
	all, err := s.remembered(ctx, tx, user)
	if err != nil {
		return 0, err
	}
	if i := slices.IndexFunc(all, func(r remembered) bool { return r.password == password }); i >= 0 {
		return all[i].id, nil
	}
	// A user removed while their try ran keeps no password.
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO pdf_passwords (user_id, ciphertext, last_opened_at)
		SELECT id, ?, ? FROM users WHERE id = ? AND disabled = 0 RETURNING id`,
		s.Secrets.Seal(secrets.PDFPassword, strconv.FormatInt(user, 10), password), s.Now().Unix(), user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errMoved
	}
	return id, err
}

// Passwords lists p's remembered passwords, latest used first, each named by
// what p may still see of the papers it opened.
func (s *Service) Passwords(ctx context.Context, p authz.Principal) ([]api.PDFPassword, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT w.id, w.opened, w.last_opened_at,
			(SELECT json_group_array(document_id ORDER BY at, id) FROM unlocked_papers WHERE password_id = w.id)
		FROM pdf_passwords w WHERE w.user_id = ? ORDER BY w.last_opened_at DESC, w.id DESC`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []api.PDFPassword{}
	var papers [][]int64
	for rows.Next() {
		var e api.PDFPassword
		var at int64
		var docs string
		if err := rows.Scan(&e.ID, &e.Opened, &at, &docs); err != nil {
			return nil, err
		}
		var ids []int64
		if err := json.Unmarshal([]byte(docs), &ids); err != nil {
			return nil, err
		}
		e.LastOpened = time.Unix(at, 0).UTC().Format(time.RFC3339)
		list, papers = append(list, e), append(papers, ids)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if !p.Has(authz.View) {
		return list, nil
	}
	for i := range list {
		seen, err := s.Store.RowsOf(ctx, p, papers[i])
		if err != nil {
			return nil, err
		}
		list[i].From, list[i].File = name(seen)
	}
	return list, nil
}

// name is the sender of most of the papers, saying how many others there are,
// or where none has a sender the first paper's file.
func name(papers []api.DocumentRow) (from, file string) {
	count := map[int64]int{}
	var most *api.Ref
	for _, d := range papers {
		if d.Sender == nil {
			continue
		}
		count[d.Sender.ID]++
		if most == nil || count[d.Sender.ID] > count[most.ID] {
			most = d.Sender
		}
	}
	switch {
	case most != nil && len(count) > 1:
		return fmt.Sprintf("%s and %d more", most.Name, len(count)-1), ""
	case most != nil:
		return most.Name, ""
	case len(papers) > 0:
		return "", papers[0].File
	}
	return "", ""
}

// Forget removes one of p's remembered passwords.
func (s *Service) Forget(ctx context.Context, p authz.Principal, id int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM pdf_passwords WHERE id = ? AND user_id = ?`, id, p.UserID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(store.ErrNotFound, err)
		}
		return nil
	})
}
