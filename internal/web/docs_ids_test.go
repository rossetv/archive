package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

type matchingIDs struct {
	IDs   []int64 `json:"ids"`
	Total int     `json:"total"`
}

func (e *docsEnv) ids(t *testing.T, user int64, params string) matchingIDs {
	t.Helper()
	rec := e.call(user, "GET", "/api/documents/ids?"+params, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ids?%s: %d %s", params, rec.Code, rec.Body)
	}
	return decodeInto[matchingIDs](t, rec)
}

func TestMatchingIDsHoldOnlyWhatTheCallerMaySee(t *testing.T) {
	e := newDocsEnv(t)
	e.seedValues(t)
	for params, want := range map[string]matchingIDs{
		"":                                      {[]int64{e.SamDoc}, 1},
		"q=energy":                              {[]int64{}, 0},
		"sender=9001":                           {[]int64{}, 0},
		fmt.Sprintf("collection=%d", e.AlexCol): {[]int64{}, 0},
	} {
		if got := e.ids(t, e.Sam, params); !slices.Equal(got.IDs, want.IDs) || got.Total != want.Total {
			t.Errorf("ids?%s as Sam: %+v, want %+v", params, got, want)
		}
	}
}

func TestMatchingIDsFollowTheListsOrder(t *testing.T) {
	e := newDocsEnv(t)
	e.D.Store.Search = func(ctx context.Context, p authz.Principal, q string, f query.Filter) ([]int64, error) {
		f.Q = q
		return search.Rank(ctx, e.DB.R, p, f)
	}
	for i, title := range []string{"Water meter", "Water water water", "Boiler water"} {
		e.addDoc(t, e.Alex, e.AlexCol, title, "application/pdf", strings.Repeat(fmt.Sprint(i), 64))
	}
	for _, params := range []string{"sort=title", "q=water"} {
		var list []int64
		for _, d := range decodeInto[api.DocumentsResponse](t, e.call(e.Alex, "GET", "/api/documents?"+params, nil)).Documents {
			list = append(list, d.ID)
		}
		if got := e.ids(t, e.Alex, params); len(list) < 3 || !slices.Equal(got.IDs, list) {
			t.Errorf("ids?%s: %v, list %v", params, got.IDs, list)
		}
	}
}

func TestMatchingIDsStopAtFiveHundred(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 600)
		INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
		SELECT ?, ?, 'Letter', 'ready', 'a.pdf', 'application/pdf', printf('%064d', i), 'upload', i, i FROM n`, e.SamCol, e.Sam)
	if got := e.ids(t, e.Sam, ""); len(got.IDs) != 500 || got.Total != 601 {
		t.Errorf("%d ids of %d, want 500 of 601", len(got.IDs), got.Total)
	}
}
