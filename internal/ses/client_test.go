package ses

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// Amazon's published examples for S3's signature, with their made-up key.
const (
	exampleID     = "AKIAIOSFODNN7EXAMPLE"
	exampleSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func TestSignatureMatchesAmazonsExamples(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ url, rang, signed, want string }{
		"get an object": {"https://examplebucket.s3.amazonaws.com/test.txt", "bytes=0-9",
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		"list objects": {"https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", "",
			"host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, err := http.NewRequest(http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.rang != "" {
				req.Header.Set("Range", tc.rang)
			}
			req.Header.Set("X-Amz-Content-Sha256", emptyHash)
			sign(req, exampleID, exampleSecret, "us-east-1", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
			want := "AWS4-HMAC-SHA256 Credential=" + exampleID + "/20130524/us-east-1/s3/aws4_request,SignedHeaders=" + tc.signed + ",Signature=" + tc.want
			if got := req.Header.Get("Authorization"); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

func fake(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{Base: srv.URL, Region: "eu-west-1", Bucket: "example-archive-inbox", Folder: "inbox/",
		KeyID: exampleID, Secret: exampleSecret}
}

func listPage(more bool, token string, objects ...string) string {
	s := `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`
	s += "<Name>example-archive-inbox</Name>"
	if more {
		s += "<IsTruncated>true</IsTruncated>"
	} else {
		s += "<IsTruncated>false</IsTruncated>"
	}
	if token != "" {
		s += "<NextContinuationToken>" + token + "</NextContinuationToken>"
	}
	for _, o := range objects {
		key, at, _ := strings.Cut(o, " ")
		s += "<Contents><Key>" + key + "</Key><LastModified>" + at + "</LastModified><Size>7</Size></Contents>"
	}
	return s + "</ListBucketResult>"
}

func TestListGivesEveryPageOldestFirst(t *testing.T) {
	t.Parallel()
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		// A token with characters that must be encoded comes back as it was given.
		switch {
		case r.URL.Path != "/example-archive-inbox" || r.URL.Query().Get("prefix") != "inbox/":
			w.WriteHeader(http.StatusBadRequest)
		case r.URL.Query().Get("continuation-token") == "":
			_, _ = io.WriteString(w, listPage(true, "1/a+b= c",
				"inbox/ 2026-01-01T00:00:00.000Z", "inbox/late 2026-01-03T00:00:00.000Z"))
		case r.URL.Query().Get("continuation-token") == "1/a+b= c" && strings.Contains(r.URL.RawQuery, "1%2Fa%2Bb%3D%20c"):
			_, _ = io.WriteString(w, listPage(false, "", "inbox/early 2026-01-02T00:00:00.000Z"))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	got, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range got {
		keys = append(keys, o.Key)
	}
	if !slices.Equal(keys, []string{"inbox/early", "inbox/late"}) || got[0].Size != 7 {
		t.Errorf("got %+v", got)
	}
}

func TestListIsNeverAPart(t *testing.T) {
	t.Parallel()
	first := "inbox/a 2026-01-01T00:00:00.000Z"
	for name, second := range map[string]struct {
		status int
		body   string
	}{
		"a page fails":         {http.StatusInternalServerError, ""},
		"a page is not a list": {http.StatusOK, "<html>busy</html>"},
		"a page is cut off":    {http.StatusOK, listPage(false, "", first)[:150]},
		"more, but no token":   {http.StatusOK, listPage(true, "", first)},
		"more, but same token": {http.StatusOK, listPage(true, "t", first)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := fake(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("continuation-token") == "" {
					_, _ = io.WriteString(w, listPage(true, "t", first))
					return
				}
				w.WriteHeader(second.status)
				_, _ = io.WriteString(w, second.body)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := c.List(ctx)
			if err == nil || got != nil || ctx.Err() != nil {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestReachAsksForOneObject(t *testing.T) {
	t.Parallel()
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("max-keys") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, listPage(true, "t", "inbox/a 2026-01-01T00:00:00.000Z"))
	})
	if err := c.Reach(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGetAndDeleteNameTheObjectAsItIs(t *testing.T) {
	t.Parallel()
	const key = "inbox/a b+c&d=é?#%"
	var deleted string
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/example-archive-inbox/inbox/a%20b%2Bc%26d%3D%C3%A9%3F%23%25" || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodDelete {
			deleted = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = io.WriteString(w, "0123456789")
	})
	ctx := context.Background()
	for limit, want := range map[int64]string{4: "0123", 100: "0123456789"} {
		got, err := c.Get(ctx, key, limit)
		if err != nil || string(got) != want {
			t.Errorf("limit %d: %q, %v", limit, got, err)
		}
	}
	if err := c.Delete(ctx, key); err != nil || deleted != "/example-archive-inbox/"+key {
		t.Errorf("deleted %q, %v", deleted, err)
	}
}

func answer(code, message string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + code + `</Code><Message>` + message +
		`</Message><AWSAccessKeyId>` + exampleID + `</AWSAccessKeyId><RequestId>4442587FB7D0A2F9</RequestId></Error>`
}

func TestAmazonsRefusalsGiveACodeAndNothingElse(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status     int
		code, want string
	}{
		"unknown key":            {403, "InvalidAccessKeyId", "InvalidAccessKeyId"},
		"wrong secret":           {403, "SignatureDoesNotMatch", "SignatureDoesNotMatch"},
		"not allowed":            {403, "AccessDenied", "AccessDenied"},
		"no bucket":              {404, "NoSuchBucket", "NoSuchBucket"},
		"moved":                  {301, "PermanentRedirect", ErrRegion},
		"signed for region":      {400, "AuthorizationHeaderMalformed", ErrRegion},
		"location":               {400, "IllegalLocationConstraintException", ErrRegion},
		"a code that is no code": {403, "no: " + exampleID, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := fake(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, answer(tc.code, "no: "+exampleID))
			})
			_, err := c.List(context.Background())
			var e *Error
			if !errors.As(err, &e) || e.Code != tc.want || e.Status != tc.status {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), exampleID) {
				t.Errorf("the key ID is in %q", err)
			}
		})
	}
}

func TestAnObjectNoLongerThereIsGone(t *testing.T) {
	t.Parallel()
	c := fake(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, answer("NoSuchKey", "The specified key does not exist."))
	})
	if _, err := c.Get(context.Background(), "inbox/a", 10); !errors.Is(err, ErrGone) {
		t.Errorf("got %v", err)
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/elsewhere" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}
	})
	if _, err := c.Get(context.Background(), "inbox/a", 10); err == nil {
		t.Error("followed")
	}
}

func TestRegionAndBucketThatCouldChangeTheAddressAreRefused(t *testing.T) {
	t.Parallel()
	for _, ok := range [][2]string{{"eu-west-1", "example-archive-inbox"}, {"us-gov-west-1", "mail.example.com"}} {
		if err := Check(ok[0], ok[1]); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range [][2]string{
		{"", "example-archive-inbox"}, {"example.com/x", "example-archive-inbox"}, {"eu-west-1.example.com", "example-archive-inbox"},
		{"eu-west-1", ""}, {"eu-west-1", ".."}, {"eu-west-1", "a/b"}, {"eu-west-1", "bucket?x=1"}, {"eu-west-1", "a..b"},
	} {
		if Check(bad[0], bad[1]) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestFolder(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]string{"": "", "/": "", "inbox": "inbox/", "inbox/": "inbox/", "/mail/in": "mail/in/"} {
		if got := Folder(typed); got != want {
			t.Errorf("%q: got %q, want %q", typed, got, want)
		}
	}
}
