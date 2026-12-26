package fakes

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

const keyID = "AKIAIOSFODNN7EXAMPLE"

type answer struct {
	status int
	body   string
	Code   string
	Next   string   `xml:"NextContinuationToken"`
	Keys   []string `xml:"Contents>Key"`
}

func ask(t *testing.T, srv *httptest.Server, method, path, key, region string) (answer, error) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261226/"+region+"/s3/aws4_request, SignedHeaders=host, Signature=00")
	req.Header.Set("X-Amz-Date", "20261226T120000Z")
	req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	resp, err := srv.Client().Transport.RoundTrip(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	a := answer{status: resp.StatusCode, body: string(body)}
	if resp.Header.Get("Content-Type") == "application/xml" {
		if err := xml.Unmarshal(body, &a); err != nil {
			t.Fatal(err)
		}
	}
	return a, nil
}

func newBucket(t *testing.T) (*S3, *httptest.Server) {
	t.Helper()
	s := NewS3("example-archive-inbox", "eu-west-1", keyID)
	s.Put("inbox/b", []byte("second"))
	s.Put("inbox/a", []byte("first"))
	s.Put("other/c", []byte("elsewhere"))
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

const list = "/example-archive-inbox?list-type=2&prefix=inbox%2F"

func TestS3ListsReadsAndDeletes(t *testing.T) {
	t.Parallel()
	s, srv := newBucket(t)
	s.SetPageSize(1)
	do := func(method, path string) answer {
		a, err := ask(t, srv, method, path, keyID, "eu-west-1")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := do("GET", list)
	second := do("GET", list+"&continuation-token="+first.Next)
	if !slices.Equal(first.Keys, []string{"inbox/a"}) || !slices.Equal(second.Keys, []string{"inbox/b"}) || first.Next == "" || second.Next != "" {
		t.Fatalf("pages: %+v then %+v", first, second)
	}
	if a := do("GET", "/example-archive-inbox/inbox/a"); a.body != "first" {
		t.Errorf("get: %+v", a)
	}
	for range 2 {
		if a := do("DELETE", "/example-archive-inbox/inbox/a"); a.status != 204 {
			t.Errorf("delete: %+v", a)
		}
	}
	if a := do("GET", "/example-archive-inbox/inbox/a"); a.status != 404 || a.Code != "NoSuchKey" {
		t.Errorf("get of a deleted object: %+v", a)
	}
	if got := s.Names(); !slices.Equal(got, []string{"inbox/b", "other/c"}) {
		t.Errorf("names: %v", got)
	}
}

func TestS3Modes(t *testing.T) {
	t.Parallel()
	const object = "/example-archive-inbox/inbox/a"
	for _, c := range []struct {
		mode         S3Mode
		method, path string
		status       int
		code         string
	}{
		{S3BadKey, "GET", list, 403, "InvalidAccessKeyId"},
		{S3BadSecret, "GET", list, 403, "SignatureDoesNotMatch"},
		{S3Denied, "GET", object, 403, "AccessDenied"},
		{S3NoBucket, "GET", list, 404, "NoSuchBucket"},
		{S3Region, "GET", list, 301, "PermanentRedirect"},
		{S3NoDelete, "DELETE", object, 403, "AccessDenied"},
		{S3NoDelete, "GET", object, 200, ""},
		{S3Page2, "GET", list + "&continuation-token=aW5ib3gvYQ==", 500, "InternalError"},
		{S3Page2, "GET", list, 200, ""},
	} {
		s, srv := newBucket(t)
		if err := s.SetMode(c.mode); err != nil {
			t.Fatal(err)
		}
		a, err := ask(t, srv, c.method, c.path, keyID, "eu-west-1")
		if err != nil || a.status != c.status || a.Code != c.code {
			t.Errorf("%s %s: %+v, %v", c.mode, c.method, a, err)
		}
		if len(s.Names()) != 3 {
			t.Errorf("%s: an object went", c.mode)
		}
	}

	s, srv := newBucket(t)
	if err := s.SetMode(S3Down); err != nil {
		t.Fatal(err)
	}
	if a, err := ask(t, srv, "GET", list, keyID, "eu-west-1"); err == nil {
		t.Errorf("down: answered %+v", a)
	}
}

func TestS3RefusesWhoeverIsNotItsReader(t *testing.T) {
	t.Parallel()
	_, srv := newBucket(t)
	for _, c := range []struct{ key, region, code string }{
		{"AKIAOTHER", "eu-west-1", "InvalidAccessKeyId"},
		{keyID, "us-east-1", "PermanentRedirect"},
	} {
		if a, err := ask(t, srv, "GET", list, c.key, c.region); err != nil || a.Code != c.code {
			t.Errorf("%s in %s: %+v, %v", c.key, c.region, a, err)
		}
	}
	resp, err := srv.Client().Get(srv.URL + list)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("unsigned: %d", resp.StatusCode)
	}
}
