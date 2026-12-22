package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rossetv/archive/internal/authz"
)

// Origin is the people through whose links something came about, stored as a JSON list.
type Origin []int64

func (o Origin) Value() (driver.Value, error) {
	if len(o) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]int64(o))
	return string(b), err
}

func (o *Origin) Scan(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("auth: origin is a %T", v)
	}
	return json.Unmarshal([]byte(s), (*[]int64)(o))
}

// with adds people to the origin; 0 is nobody.
func (o Origin) with(more ...int64) Origin {
	all := slices.DeleteFunc(slices.Concat(o, more), func(id int64) bool { return id == 0 })
	slices.Sort(all)
	return slices.Compact(all)
}

// linkOrigin is the origin of what is set up through a link with this payload.
func linkOrigin(payload []byte) (Origin, error) {
	var p struct {
		By  int64  `json:"by"`
		Via Origin `json:"via"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, ErrInvalidLink
	}
	return p.Via.with(p.By), nil
}

// SessionOrigin returns the origin of a session, and ErrNoSession when it has ended.
// A request without a session (id 0) has none.
func (s *Service) SessionOrigin(ctx context.Context, tx *sql.Tx, id, userID int64) (o Origin, err error) {
	if id == 0 {
		return nil, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT origin FROM sessions WHERE id = ? AND user_id = ?`, id, userID).Scan(&o)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNoSession
	}
	return o, err
}

// StoredLinkOrigin returns the origin a link with this token hash gives, used or not.
func (s *Service) StoredLinkOrigin(ctx context.Context, tx *sql.Tx, hash []byte) (Origin, error) {
	var payload string
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM links WHERE token_hash = ?`, hash).Scan(&payload); err != nil {
		return nil, mapNoRows(err)
	}
	return linkOrigin([]byte(payload))
}

// changeOrigin is the origin of a password or code being set: that of linkToken when
// it is a live passkey link of the person's own, else that of the session keep.
func (s *Service) changeOrigin(ctx context.Context, tx *sql.Tx, userID, keep int64, linkToken string) (Origin, error) {
	if linkToken != "" {
		l, err := liveLinkFor(ctx, tx, LinkPasskey, linkToken, s.now().Unix())
		if err == nil && l.UserID == userID {
			return linkOrigin(l.Payload)
		}
		if err != nil && !errors.Is(err, ErrInvalidLink) {
			return nil, err
		}
	}
	return s.SessionOrigin(ctx, tx, keep, userID)
}

// Ended is somebody whose sign-in, or part of it, a change of access ends.
type Ended struct {
	UserID int64
	Name   string
}

var errEndsSignIn = errors.New("this change ends how somebody signs in")

type judgeEnded struct{}

// JudgingEnded has a change of access that ends how people sign in judged by judge, once
// it is made and still inside its transaction. An error abandons it, and so does no judge.
func JudgingEnded(ctx context.Context, judge func(View, []Ended) error) context.Context {
	return context.WithValue(ctx, judgeEnded{}, judge)
}

func (s *Service) judgeEnded(ctx context.Context, tx *sql.Tx, ended []Ended) error {
	if len(ended) == 0 {
		return nil
	}
	judge, ok := ctx.Value(judgeEnded{}).(func(View, []Ended) error)
	if !ok {
		return errEndsSignIn
	}
	return judge(View{ctx, tx, s, new(changeMaker), new([]Guard)}, ended)
}

// endOutgrown ends the ways in and sessions that a person has through people who hold
// less than after, what the person now holds. Where there are any, or a connection of
// Claude's is one, all their connections end too; where there are none it returns nil.
func (s *Service) endOutgrown(ctx context.Context, tx *sql.Tx, after authz.Principal) (*Ended, error) {
	id := after.UserID
	origins, err := int64s(ctx, tx, `SELECT DISTINCT j.value FROM (
		SELECT password_origin AS o FROM users WHERE id = ?1 UNION ALL SELECT code_origin FROM users WHERE id = ?1
		UNION ALL SELECT origin FROM passkeys WHERE user_id = ?1 UNION ALL SELECT origin FROM sessions WHERE user_id = ?1
		UNION ALL SELECT origin FROM oauth_codes WHERE user_id = ?1 UNION ALL SELECT origin FROM oauth_tokens WHERE user_id = ?1
		) x, json_each(x.o) j WHERE j.value != ?1`, id)
	if err != nil {
		return nil, err
	}
	var short Origin
	for _, by := range origins {
		held, err := holdings(ctx, tx, by)
		if err != nil {
			return nil, err
		}
		if gains(held, after) {
			short = append(short, by)
		}
	}
	if len(short) == 0 {
		return nil, nil
	}
	const outgrown = `EXISTS (SELECT 1 FROM json_each(origin) o JOIN json_each(?) s ON s.value = o.value)`
	for _, q := range []string{
		`UPDATE users SET password_hash = NULL, totp_secret_enc = NULL, password_origin = '[]', code_origin = '[]' WHERE id = ?
			AND EXISTS (SELECT 1 FROM (SELECT value FROM json_each(password_origin) UNION ALL SELECT value FROM json_each(code_origin)) o
				JOIN json_each(?) s ON s.value = o.value)`,
		`DELETE FROM passkeys WHERE user_id = ? AND ` + outgrown,
		`DELETE FROM sessions WHERE user_id = ? AND ` + outgrown,
	} {
		if _, err := tx.ExecContext(ctx, q, id, short); err != nil {
			return nil, err
		}
	}
	for _, q := range []string{
		`DELETE FROM oauth_codes WHERE user_id = ?`, `DELETE FROM oauth_tokens WHERE user_id = ?`,
		`DELETE FROM upload_links WHERE user_id = ?`, `UPDATE users SET sign_in_ended = 1 WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return nil, err
		}
	}
	e := Ended{UserID: id}
	err = tx.QueryRowContext(ctx, `SELECT CASE name WHEN '' THEN email ELSE name END FROM users WHERE id = ?`, id).Scan(&e.Name)
	return &e, err
}
