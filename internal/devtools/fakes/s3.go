// Package fakes stands in for Amazon S3, Amazon SES and a sending server, for tests and the
// browser tests' stand-in. The program never uses it.
package fakes

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// S3Mode is what the fake bucket does with requests.
type S3Mode string

const (
	S3OK        S3Mode = "ok"
	S3BadKey    S3Mode = "badkey"    // InvalidAccessKeyId
	S3BadSecret S3Mode = "badsecret" // SignatureDoesNotMatch
	S3Denied    S3Mode = "denied"    // AccessDenied
	S3NoBucket  S3Mode = "nobucket"  // NoSuchBucket
	S3Region    S3Mode = "region"    // the bucket is in another region: PermanentRedirect
	S3Down      S3Mode = "down"      // the connection closes without an answer
	S3NoDelete  S3Mode = "nodelete"  // AccessDenied to every delete
	S3Page2     S3Mode = "page2"     // InternalError to every page of a list after the first
)

type object struct {
	raw      []byte
	modified time.Time
}

// S3 is one bucket in memory, addressed path style. It checks who a request says it is from,
// not the signature itself.
type S3 struct {
	bucket, region, keyID string

	mu       sync.Mutex
	mode     S3Mode
	pageSize int
	objects  map[string]object
	last     time.Time
}

// NewS3 makes an empty bucket that only the access key ID given may read.
func NewS3(bucket, region, keyID string) *S3 {
	return &S3{bucket: bucket, region: region, keyID: keyID, mode: S3OK, pageSize: 1000, objects: map[string]object{}}
}

// SetMode changes what the next requests are answered.
func (s *S3) SetMode(m S3Mode) error {
	if !slices.Contains([]S3Mode{S3OK, S3BadKey, S3BadSecret, S3Denied, S3NoBucket, S3Region, S3Down, S3NoDelete, S3Page2}, m) {
		return fmt.Errorf("unknown S3 mode %q", m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = m
	return nil
}

// SetPageSize sets how many objects a list returns at once, 1000 to start with as Amazon does.
func (s *S3) SetPageSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageSize = n
}

// Put saves an object. Each is newer than the one saved before it.
func (s *S3) Put(name string, raw []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := time.Now().UTC().Truncate(time.Millisecond)
	if !t.After(s.last) {
		t = s.last.Add(time.Millisecond)
	}
	s.last = t
	s.objects[name] = object{raw: bytes.Clone(raw), modified: t}
}

// Names lists the objects still in the bucket, sorted.
func (s *S3) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.objects))
}

type s3Error struct {
	XMLName  xml.Name `xml:"Error"`
	Code     string
	Message  string
	KeyID    string `xml:"AWSAccessKeyId,omitempty"`
	Bucket   string `xml:"BucketName,omitempty"`
	Key      string `xml:",omitempty"`
	Endpoint string `xml:",omitempty"`
	Request  string `xml:"RequestId"`
}

func writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, e s3Error) {
	e.Request = "FAKEREQUEST000000"
	writeXML(w, status, e)
}

func (s *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	mode, size := s.mode, s.pageSize
	s.mu.Unlock()
	if mode == S3Down {
		panic(http.ErrAbortHandler)
	}

	// AWS4-HMAC-SHA256 Credential=<key>/<date>/<region>/s3/aws4_request, SignedHeaders=…, Signature=…
	auth, signed := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=")
	credential, rest, _ := strings.Cut(auth, ",")
	scope := strings.Split(credential, "/")
	if !signed || len(scope) != 5 || scope[3] != "s3" || scope[4] != "aws4_request" ||
		!strings.Contains(rest, "SignedHeaders=") || !strings.Contains(rest, "Signature=") {
		refuse(w, http.StatusForbidden, s3Error{Code: "AccessDenied", Message: "Access Denied"})
		return
	}
	if r.Header.Get("X-Amz-Date") == "" {
		refuse(w, http.StatusForbidden, s3Error{Code: "AccessDenied", Message: "AWS authentication requires a valid Date or x-amz-date header"})
		return
	}
	if r.Header.Get("X-Amz-Content-Sha256") == "" {
		refuse(w, http.StatusBadRequest, s3Error{Code: "InvalidRequest", Message: "Missing required header for this request: x-amz-content-sha256"})
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch {
	case mode == S3BadKey || scope[0] != s.keyID:
		refuse(w, http.StatusForbidden, s3Error{Code: "InvalidAccessKeyId", KeyID: scope[0],
			Message: "The AWS Access Key Id you provided does not exist in our records."})
	case mode == S3BadSecret:
		refuse(w, http.StatusForbidden, s3Error{Code: "SignatureDoesNotMatch", KeyID: scope[0],
			Message: "The request signature we calculated does not match the signature you provided. Check your key and signing method."})
	case mode == S3NoBucket || bucket != s.bucket:
		refuse(w, http.StatusNotFound, s3Error{Code: "NoSuchBucket", Bucket: bucket, Message: "The specified bucket does not exist"})
	case mode == S3Region || scope[2] != s.region:
		region := s.region
		if mode == S3Region {
			region = "us-west-2"
			if s.region == region {
				region = "eu-west-1"
			}
		}
		w.Header().Set("X-Amz-Bucket-Region", region)
		refuse(w, http.StatusMovedPermanently, s3Error{Code: "PermanentRedirect", Bucket: bucket,
			Endpoint: "s3." + region + ".amazonaws.com",
			Message:  "The bucket you are attempting to access must be addressed using the specified endpoint. Please send all future requests to this endpoint."})
	case mode == S3Denied || mode == S3NoDelete && r.Method == http.MethodDelete:
		refuse(w, http.StatusForbidden, s3Error{Code: "AccessDenied", Message: "Access Denied"})
	case r.Method == http.MethodGet && key == "":
		s.list(w, r, mode, size)
	case r.Method == http.MethodGet:
		s.get(w, r, key)
	case r.Method == http.MethodDelete && key != "":
		s.mu.Lock()
		delete(s.objects, key)
		s.mu.Unlock()
		// Amazon answers the same whether or not the object was there.
		w.WriteHeader(http.StatusNoContent)
	default:
		refuse(w, http.StatusMethodNotAllowed, s3Error{Code: "MethodNotAllowed", Message: "The specified method is not allowed against this resource."})
	}
}

func (s *S3) get(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	o, ok := s.objects[key]
	s.mu.Unlock()
	if !ok {
		refuse(w, http.StatusNotFound, s3Error{Code: "NoSuchKey", Key: key, Message: "The specified key does not exist."})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", etag(o.raw))
	http.ServeContent(w, r, "", o.modified, bytes.NewReader(o.raw))
}

func etag(raw []byte) string { return fmt.Sprintf(`"%.16x"`, sha256.Sum256(raw)) }

type listResult struct {
	XMLName      xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
	Name         string
	Prefix       string
	Token        string `xml:"ContinuationToken,omitempty"`
	Next         string `xml:"NextContinuationToken,omitempty"`
	KeyCount     int
	MaxKeys      int
	EncodingType string `xml:",omitempty"`
	IsTruncated  bool
	Contents     []listed
}

type listed struct {
	Key          string
	LastModified string
	ETag         string
	Size         int
	StorageClass string
}

// list is ListObjectsV2: keys in byte order, a token where there is more.
func (s *S3) list(w http.ResponseWriter, r *http.Request, mode S3Mode, size int) {
	q := r.URL.Query()
	res := listResult{Name: s.bucket, Prefix: q.Get("prefix"), Token: q.Get("continuation-token"),
		MaxKeys: 1000, EncodingType: q.Get("encoding-type")}
	invalid := func(message string) {
		refuse(w, http.StatusBadRequest, s3Error{Code: "InvalidArgument", Message: message})
	}
	if v := q.Get("max-keys"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			invalid("Provided max-keys not an integer or within integer range")
			return
		}
		res.MaxKeys = n
	}
	after, err := base64.StdEncoding.DecodeString(res.Token)
	if err != nil {
		invalid("The continuation token provided is incorrect")
		return
	}
	if res.Token != "" && mode == S3Page2 {
		refuse(w, http.StatusInternalServerError, s3Error{Code: "InternalError", Message: "We encountered an internal error. Please try again."})
		return
	}
	encode := func(v string) string {
		if res.EncodingType != "url" {
			return v
		}
		return strings.ReplaceAll(url.QueryEscape(v), "%2F", "/")
	}
	limit := min(res.MaxKeys, size, 1000)
	s.mu.Lock()
	for _, key := range slices.Sorted(maps.Keys(s.objects)) {
		if !strings.HasPrefix(key, res.Prefix) || res.Token != "" && key <= string(after) {
			continue
		}
		if len(res.Contents) == limit {
			if limit > 0 {
				res.IsTruncated = true
				res.Next = base64.StdEncoding.EncodeToString(after)
			}
			break
		}
		o := s.objects[key]
		res.Contents = append(res.Contents, listed{Key: encode(key), LastModified: o.modified.Format("2006-01-02T15:04:05.000Z"),
			ETag: etag(o.raw), Size: len(o.raw), StorageClass: "STANDARD"})
		after = []byte(key)
	}
	s.mu.Unlock()
	res.KeyCount, res.Prefix = len(res.Contents), encode(res.Prefix)
	writeXML(w, http.StatusOK, res)
}
