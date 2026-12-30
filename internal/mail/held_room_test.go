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
	type rows struct {
		from    string
		n, size int
	}
	for name, tc := range map[string]struct {
		held []rows
		from string
		full bool
	}{
		"a domain's count":            {[]rows{{"a@example.com", limits.HeldMailDomainMaxCount, 1}}, "b@example.com", true},
		"one under it":                {[]rows{{"a@example.com", limits.HeldMailDomainMaxCount - 1, 1}}, "b@example.com", false},
		"a domain's bytes":            {[]rows{{"a@example.com", 1, domain}}, "b@example.com", true},
		"another domain":              {[]rows{{"a@example.com", 1, domain}}, "a@example.net", false},
		"a subdomain":                 {[]rows{{"a@example.com", 1, domain}}, "a@mail.example.com", true},
		"a sibling subdomain":         {[]rows{{"a@one.example.com", 1, domain}}, "a@two.example.com", true},
		"written otherwise":           {[]rows{{"a@example.com", 1, domain}}, "a@Example.COM.", true},
		"a name under a second level": {[]rows{{"a@one.co.uk", 1, domain}}, "a@two.co.uk", false},
		"and its subdomain":           {[]rows{{"a@one.co.uk", 1, domain}}, "a@mail.one.co.uk", true},
		"no From and a broken one":    {[]rows{{"", 1, domain}}, "a@localhost", true},
		"no From and a named one":     {[]rows{{"", 1, domain}}, "a@example.com", false},
		"the total":                   {[]rows{{"a@a.example", 1, domain}, {"a@b.example", 1, domain}, {"a@c.example", 1, domain}, {"a@d.example", 1, domain}, {"a@e.example", 1, total - 4*domain}}, "a@f.example", true},
		"all the messages":            {[]rows{{"a@a.example", 40, 1}, {"a@b.example", 40, 1}, {"a@c.example", 40, 1}, {"a@d.example", 40, 1}, {"a@e.example", 40, 1}}, "a@f.example", true},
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
			got, err := heldRoom(context.Background(), e.d.R, tc.from, "new", 1, "box", 1)
			if err != nil || got.full != tc.full {
				t.Errorf("full = %v, %v", got.full, err)
			}
		})
	}
}
