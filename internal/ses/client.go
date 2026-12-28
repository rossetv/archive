// Package ses reads what Amazon SES saves in an S3 bucket, and what Amazon
// wrote at the top of each message there.
package ses

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrRegion is the code of an Error for a bucket that is in another region.
const ErrRegion = "WrongRegion"

// ErrGone says an object is no longer in the bucket.
var ErrGone = errors.New("the object is no longer in the bucket")

// Error is Amazon's refusal. It holds nothing else of the answer, which quotes
// the access key ID.
type Error struct {
	Code   string
	Status int
}

func (e *Error) Error() string { return fmt.Sprintf("Amazon answered %d %s", e.Status, e.Code) }

var (
	regionName = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]{1,2}$`)
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	codeName   = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
)

// Check refuses a region or a bucket name that may not be put into an address.
func Check(region, bucket string) error {
	if !regionName.MatchString(region) {
		return &Error{Code: ErrRegion}
	}
	if !bucketName.MatchString(bucket) || strings.Contains(bucket, "..") {
		return &Error{Code: "InvalidBucketName"}
	}
	return nil
}

// Folder turns what was typed into the prefix of the messages' names.
func Folder(typed string) string {
	f := strings.Trim(strings.TrimSpace(typed), "/")
	if f == "" {
		return ""
	}
	return f + "/"
}

// Client reads one folder of one bucket.
type Client struct {
	HTTP *http.Client
	// Base replaces Amazon's address when set.
	Base   string
	Region string
	Bucket string
	Folder string
	KeyID  string
	Secret string
	Now    func() time.Time
}

// Object is a file in the bucket.
type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

type listing struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool
	NextContinuationToken string
	Contents              []struct {
		Key          string
		Size         int64
		LastModified time.Time
	}
}

// maxPage is well above what a page of 1000 names takes.
const maxPage = 8 << 20

// List gives every object in the folder, oldest first: all of them or an error,
// never a part, since what is missing from it counts as gone.
func (c *Client) List(ctx context.Context) ([]Object, error) {
	var out []Object
	token, seen := "", map[string]bool{}
	for {
		page, err := c.page(ctx, token, 0)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Contents {
			if !strings.HasSuffix(o.Key, "/") {
				out = append(out, Object{Key: o.Key, Size: o.Size, Modified: o.LastModified})
			}
		}
		if !page.IsTruncated {
			break
		}
		token = page.NextContinuationToken
		if token == "" || seen[token] {
			return nil, errors.New("the list from Amazon says there is more but does not say where")
		}
		seen[token] = true
	}
	slices.SortStableFunc(out, func(a, b Object) int { return a.Modified.Compare(b.Modified) })
	return out, nil
}

// Reach asks for one object, to try the bucket and the key.
func (c *Client) Reach(ctx context.Context) error {
	_, err := c.page(ctx, "", 1)
	return err
}

func (c *Client) page(ctx context.Context, token string, max int) (listing, error) {
	q := url.Values{"list-type": {"2"}}
	if c.Folder != "" {
		q.Set("prefix", c.Folder)
	}
	if token != "" {
		q.Set("continuation-token", token)
	}
	if max > 0 {
		q.Set("max-keys", fmt.Sprint(max))
	}
	var page listing
	res, err := c.do(ctx, http.MethodGet, "", q)
	if err != nil {
		return page, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPage))
	if err != nil {
		return page, err
	}
	if err := xml.Unmarshal(body, &page); err != nil {
		return page, fmt.Errorf("the list from Amazon cannot be read: %w", err)
	}
	return page, nil
}

// Get reads an object, as far as limit bytes.
func (c *Client) Get(ctx context.Context, key string, limit int64) ([]byte, error) {
	res, err := c.do(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	return io.ReadAll(io.LimitReader(res.Body, limit))
}

// Delete removes an object.
func (c *Client) Delete(ctx context.Context, key string) error {
	res, err := c.do(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// do sends one signed request and gives the answer of a successful one.
func (c *Client) do(ctx context.Context, method, key string, q url.Values) (*http.Response, error) {
	if err := Check(c.Region, c.Bucket); err != nil {
		return nil, err
	}
	base := strings.TrimRight(c.Base, "/")
	if base == "" {
		base = "https://s3." + c.Region + ".amazonaws.com"
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	u.Path += "/" + c.Bucket
	if key != "" {
		u.Path += "/" + key
	}
	// What is signed and what is sent must be encoded alike.
	u.RawPath = encode(u.Path, true)
	u.RawQuery = query(q)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	req.Header.Set("X-Amz-Content-Sha256", emptyHash)
	sign(req, c.KeyID, c.Secret, c.Region, now())

	hc := http.Client{}
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	// A redirect would need another signature, and would take the request elsewhere.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	defer func() { _ = res.Body.Close() }()
	return nil, refusal(res)
}

func refusal(res *http.Response) error {
	var answer struct{ Code string }
	// An answer that is not XML leaves the code empty, and the status says the rest.
	_ = xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&answer)
	code := answer.Code
	if !codeName.MatchString(code) {
		code = ""
	}
	switch {
	case code == "NoSuchKey":
		return ErrGone
	case res.StatusCode == http.StatusMovedPermanently, code == "PermanentRedirect",
		code == "AuthorizationHeaderMalformed", code == "IllegalLocationConstraintException":
		code = ErrRegion
	}
	return &Error{Code: code, Status: res.StatusCode}
}

const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// sign adds Amazon's Signature Version 4 to a request without a body, over the
// host and every header the request has.
func sign(req *http.Request, keyID, secret, region string, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	req.Header.Set("X-Amz-Date", stamp)

	values := map[string]string{"host": req.URL.Host}
	for k, v := range req.Header {
		values[strings.ToLower(k)] = strings.TrimSpace(strings.Join(v, ","))
	}
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	slices.Sort(names)
	var headers strings.Builder
	for _, k := range names {
		headers.WriteString(k + ":" + values[k] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, headers.String(), signed, values["x-amz-content-sha256"]}, "\n")

	day := stamp[:8]
	scope := day + "/" + region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := []byte("AWS4" + secret)
	for _, part := range []string{day, region, "s3", "aws4_request"} {
		key = mac(key, part)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+keyID+"/"+scope+
		",SignedHeaders="+signed+",Signature="+hex.EncodeToString(mac(key, toSign)))
}

func mac(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

// query writes parameters as they are signed: sorted by name, a space as %20.
func query(q url.Values) string {
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	slices.Sort(names)
	var parts []string
	for _, k := range names {
		for _, v := range q[k] {
			parts = append(parts, encode(k, false)+"="+encode(v, false))
		}
	}
	return strings.Join(parts, "&")
}

// encode percent-encodes all but the characters Amazon leaves alone, and the
// slashes of a path.
func encode(s string, path bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~', c == '/' && path:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
