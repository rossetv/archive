// Package mcp serves Archive to Claude as an MCP server over streamable HTTP.
// Every request must carry a bearer token; the principal it names, marked as
// acting through Claude, is the only identity a tool ever uses, so each tool
// sees exactly what that person may see. No tool empties the Trash or deletes
// a document for good, and none touches users, groups, collections, plain-language
// rules or secrets. The only settings any changes are the attributes and their
// rules, each after the person says yes.
package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/handover"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
	"github.com/rossetv/archive/internal/uploadlink"
)

// Verifier turns a bearer token into the person it acts as. *oauth.Server is
// one (direct mode); in Cloudflare mode the app wraps the Access verifier. Verify
// returns oauth.ErrInvalidToken for a token it does not accept; any other error
// is a failure of Archive, not of the caller. Challenge is the WWW-Authenticate
// value sent with a 401.
type Verifier interface {
	Verify(ctx context.Context, token string) (authz.Principal, error)
	Challenge(ctx context.Context) string
}

// Rerunner queues a document to be read again ("text"), classified again
// ("classify") or have its failed step redone ("retry"). The pipeline implements it.
type Rerunner interface {
	Rerun(ctx context.Context, p authz.Principal, id int64, what string) error
}

// MeaningFunc finds the documents p may see that best match text by meaning,
// best first, at most k, under the filter's conditions.
type MeaningFunc func(ctx context.Context, p authz.Principal, text string, f query.Filter, k int) ([]search.Match, error)

// Deps is what the server needs. Meaning may be nil while no embedding model is
// set up; meaning searches then answer that they are unavailable.
type Deps struct {
	Verifier Verifier
	DB       *db.DB
	Store    *store.Store
	Taxonomy *taxonomy.Service
	// Attributes changes the attributes themselves.
	Attributes *attrchange.Service
	// Reprocess goes through filed documents again.
	Reprocess *reprocess.Service
	Uploads   *uploadlink.Service
	Health    *health.Registry
	SecLog    *seclog.Log
	Rerun     Rerunner
	Meaning   MeaningFunc
	// Pages returns a page of a document p may see as a JPEG, and
	// store.ErrNotFound for any other.
	Pages     func(ctx context.Context, p authz.Principal, id int64, page int) ([]byte, error)
	PublicURL func(ctx context.Context) (string, error)
	// Now is the clock of a question's expiry and the hourly caps; nil is time.Now.
	Now func() time.Time
	// ClientIP names the caller's address for the security log; nil leaves it blank.
	ClientIP func(*http.Request) string
	// Handover copies documents to other apps; nil is no tool for it. Files and
	// Heavy are what it reads and converts them with.
	Handover *handover.Client
	Files    *files.Store
	Heavy    imaging.Heavy
}

type (
	principalKey struct{}
	clientIPKey  struct{}
	// callerKey holds the HTTP request's context: a tool's own does not end when
	// the caller goes.
	callerKey struct{}
)

func clientIPFrom(ctx context.Context) string {
	s, _ := ctx.Value(clientIPKey{}).(string)
	return s
}

// New returns the handler to mount at /mcp.
func New(d Deps) http.Handler {
	cache := sdk.NewSchemaCache()
	g := newGuard()
	inner := sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		p, _ := r.Context().Value(principalKey{}).(authz.Principal)
		return newServer(d, g, p, cache)
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := authenticate(d.Verifier, w, r)
		if !ok {
			return
		}
		p.ViaClaude = true
		ctx := context.WithValue(r.Context(), principalKey{}, p)
		ctx = context.WithValue(ctx, callerKey{}, r.Context())
		if d.ClientIP != nil {
			ctx = context.WithValue(ctx, clientIPKey{}, d.ClientIP(r))
		}
		inner.ServeHTTP(w, r.WithContext(ctx))
	})
}

// bearer returns the token of a request: the Authorization bearer, else the
// Cloudflare Access header. Cookies are never read.
func bearer(r *http.Request) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return cfaccess.TokenFrom(r)
}

func authenticate(v Verifier, w http.ResponseWriter, r *http.Request) (authz.Principal, bool) {
	w.Header().Set("Cache-Control", "no-store")
	var p authz.Principal
	err := oauth.ErrInvalidToken
	if tok := bearer(r); tok != "" {
		p, err = v.Verify(r.Context(), tok)
	}
	switch {
	case err == nil:
		return p, true
	case errors.Is(err, oauth.ErrInvalidToken):
		w.Header().Set("WWW-Authenticate", v.Challenge(r.Context()))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	default:
		slog.Error("mcp: verify token", "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}
	return authz.Principal{}, false
}
