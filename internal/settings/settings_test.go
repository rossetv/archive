package settings

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/secrets"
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

func TestAnInboxOfEachKindSaysWhenItIsSetUpAndWhereItsSecretGoes(t *testing.T) {
	ses := Mail{Kind: KindSES, SESRegion: "eu-west-1", SESBucket: "example-archive-inbox", SESAccessKeyID: "AKIAIOSFODNN7EXAMPLE"}
	noRegion, noBucket, noKey := ses, ses, ses
	noRegion.SESRegion, noBucket.SESBucket, noKey.SESAccessKeyID = "", "", ""
	for name, tc := range map[string]struct {
		m                  Mail
		setUp              bool
		secret, secretHost string
	}{
		"no kind is a mailbox":       {Mail{Host: "imap.example.com"}, true, secrets.MailPassword, "imap.example.com"},
		"a mailbox without a server": {Mail{Kind: KindIMAP}, false, secrets.MailPassword, ""},
		"SES":                        {ses, true, secrets.SESSecretKey, "eu-west-1/example-archive-inbox"},
		"SES without a region":       {noRegion, false, secrets.SESSecretKey, "/example-archive-inbox"},
		"SES without a bucket":       {noBucket, false, secrets.SESSecretKey, "eu-west-1/"},
		"SES without a key":          {noKey, false, secrets.SESSecretKey, "eu-west-1/example-archive-inbox"},
	} {
		secret, host := tc.m.Secret()
		if tc.m.SetUp() != tc.setUp || secret != tc.secret || host != tc.secretHost {
			t.Errorf("%s: set up %v, secret %q for %q", name, tc.m.SetUp(), secret, host)
		}
	}
}

func TestConfirmationsAreReadyOnlyWhenOnAndComplete(t *testing.T) {
	ctx := context.Background()
	full := Confirmations{On: true, Host: "smtp.example.com", From: "archive@example.com"}
	off, noHost, noFrom := full, full, full
	off.On, noHost.Host, noFrom.From = false, "", ""
	for name, tc := range map[string]struct {
		cfg    *Confirmations
		public string
		want   bool
	}{
		"complete":          {&full, "https://archive.example.com", true},
		"never set":         {nil, "https://archive.example.com", false},
		"off":               {&off, "https://archive.example.com", false},
		"no server":         {&noHost, "https://archive.example.com", false},
		"no sender":         {&noFrom, "https://archive.example.com", false},
		"no public address": {&full, "", false},
	} {
		s := newStore(t)
		if tc.cfg != nil {
			if err := s.Put(ctx, KeyConfirmations, *tc.cfg); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Put(ctx, KeyPublicURL, tc.public); err != nil {
			t.Fatal(err)
		}
		_, public, ok, err := s.ConfirmationsReady(ctx)
		if err != nil || ok != tc.want || public != tc.public {
			t.Errorf("%s: ok %v, public %q, %v", name, ok, public, err)
		}
	}
}
