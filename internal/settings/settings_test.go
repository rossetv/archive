package settings

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/db"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return New(d)
}

func TestPutThenGetRoundTripsAndOverwrites(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	var got TrustedProxies
	if ok, err := s.Get(ctx, KeyTrustedProxies, &got); ok || err != nil {
		t.Fatalf("unset key: %v %v", ok, err)
	}
	if err := s.Put(ctx, KeyTrustedProxies, TrustedProxies{CIDRs: []string{"10.0.0.0/8"}, Header: "X-Forwarded-For"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, KeyTrustedProxies, TrustedProxies{CIDRs: []string{"192.0.2.0/24"}, Header: "CF-Connecting-IP"}); err != nil {
		t.Fatal(err)
	}
	v, err := s.TrustedProxies(ctx)
	if err != nil || v.Header != "CF-Connecting-IP" || v.CIDRs[0] != "192.0.2.0/24" {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestDefaults(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	m, _ := s.Mail(ctx)
	si, _ := s.SignIn(ctx)
	if m.IntervalMinutes != 10 || !m.RequireAuthenticated || si.Mode != ModeDirect {
		t.Fatalf("defaults: %+v %+v", m, si)
	}
	// A stored false must survive: the default only applies to an unset key.
	if err := s.Put(ctx, KeyMail, Mail{Host: "imap.example.com", RequireAuthenticated: false}); err != nil {
		t.Fatal(err)
	}
	m, _ = s.Mail(ctx)
	if m.RequireAuthenticated || m.Host != "imap.example.com" || m.IntervalMinutes != 10 {
		t.Fatalf("stored mail: %+v", m)
	}
}

func TestOnChangeSeesKeyOnly(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	var keys []string
	s.OnChange = func(_ context.Context, k string) { keys = append(keys, k) }
	_ = s.Put(ctx, KeyPublicURL, "https://archive.example.com")
	if len(keys) != 1 || keys[0] != KeyPublicURL {
		t.Fatalf("keys = %v", keys)
	}
	if u, _ := s.PublicURL(ctx); u != "https://archive.example.com" {
		t.Fatalf("url = %q", u)
	}
}

func TestNormalizePublicURLAcceptsLoopbackOverHTTP(t *testing.T) {
	for _, in := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080", "http://[::1]"} {
		if _, err := NormalizePublicURL(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{"http://192.168.1.5:8080", "http://nas.local"} {
		if _, err := NormalizePublicURL(in); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
}
