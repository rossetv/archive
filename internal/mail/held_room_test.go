package mail

import (
	"context"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/limits"
)

func TestOneDomainAndAllTogetherHaveAShareOfHeldMail(t *testing.T) {
	t.Parallel()
	const domain, total = limits.HeldMailDomainMaxBytes, limits.HeldMailMaxTotalBytes
	// taken is what a message is refused for.
	const room, share, full = "", "share", "full"
	type rows struct {
		from    string
		n, size int
	}
	for name, tc := range map[string]struct {
		held   []rows
		from   string
		want   string
		listed bool
	}{
		"a domain's count":                {[]rows{{"a@example.com", limits.HeldMailDomainMaxCount, 1}}, "b@example.com", share, false},
		"one under it":                    {[]rows{{"a@example.com", limits.HeldMailDomainMaxCount - 1, 1}}, "b@example.com", room, false},
		"a domain's bytes":                {[]rows{{"a@example.com", 1, domain}}, "b@example.com", share, false},
		"another domain":                  {[]rows{{"a@example.com", 1, domain}}, "a@example.net", room, false},
		"a subdomain":                     {[]rows{{"a@example.com", 1, domain}}, "a@mail.example.com", share, false},
		"a sibling subdomain":             {[]rows{{"a@one.example.com", 1, domain}}, "a@two.example.com", share, false},
		"written otherwise":               {[]rows{{"a@example.com", 1, domain}}, "a@Example.COM.", share, false},
		"a name under a second level":     {[]rows{{"a@one.co.uk", 1, domain}}, "a@two.co.uk", room, false},
		"and its subdomain":               {[]rows{{"a@one.co.uk", 1, domain}}, "a@mail.one.co.uk", share, false},
		"no From and a broken one":        {[]rows{{"", 1, domain}}, "a@localhost", share, false},
		"no From and a named one":         {[]rows{{"", 1, domain}}, "a@example.com", room, false},
		"the total":                       {[]rows{{"a@a.example", 1, domain}, {"a@b.example", 1, domain}, {"a@c.example", 1, domain}, {"a@d.example", 1, domain}, {"a@e.example", 1, total - 4*domain}}, "a@f.example", full, false},
		"all the messages":                {[]rows{{"a@a.example", 40, 1}, {"a@b.example", 40, 1}, {"a@c.example", 40, 1}, {"a@d.example", 40, 1}, {"a@e.example", 40, 1}}, "a@f.example", full, false},
		"a listed sender in a full share": {[]rows{{"a@example.com", limits.HeldMailDomainMaxCount, 1}}, "b@example.com", room, true},
		"a listed sender over the total":  {[]rows{{"a@a.example", 1, total}}, "a@f.example", full, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			i := 0
			for _, r := range tc.held {
				for range r.n {
					i++
					if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES (?, 1, ?, ?, 2)`,
						r.from, fmt.Sprintf("%064d", i), r.size); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := heldRoom(context.Background(), e.d.R, tc.from, tc.listed, "new", 1, "box", 1)
			said := room
			switch {
			case got.full:
				said = full
			case got.share:
				said = share
			}
			if err != nil || said != tc.want {
				t.Errorf("refused for %q, %v", said, err)
			}
		})
	}
}
