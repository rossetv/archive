package mail

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/ses"
	"github.com/rossetv/archive/internal/settings"
)

const (
	// setupNotice is the object Amazon writes once, when a rule is pointed at a bucket.
	setupNotice = "AMAZON_SES_SETUP_NOTIFICATION"
	// largeHead is what is read of a message too large to file: enough for its
	// addresses, sender and subject.
	largeHead = 256 << 10
)

// sesSource reads the messages Amazon SES saves in a bucket, one object each.
type sesSource struct {
	client *ses.Client
	// objects is the last list, by the numbers given to it.
	objects map[msgUID]ses.Object
	// raw is the message rawOf, read for its header and kept for the read of the
	// whole that follows.
	raw   []byte
	rawOf msgUID
	// lost says that the last request got no answer from Amazon.
	lost bool
}

func (s *Service) sesInbox(cfg settings.Mail, secret string) *inbox {
	return &inbox{source: &sesSource{client: s.sesClient(cfg, secret)}, cfg: cfg, box: mailboxKey(cfg)}
}

// sesClient reads cfg's bucket, through the outgoing proxy where there is one.
func (s *Service) sesClient(cfg settings.Mail, secret string) *ses.Client {
	d := s.dialer()
	return &ses.Client{
		HTTP: &http.Client{Transport: &http.Transport{
			DialTLSContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				// The transport's context does not end with the request's.
				ctx, cancel := context.WithTimeout(ctx, dialTimeout)
				defer cancel()
				return d.DialTLS(ctx, addr, "http/1.1")
			},
		}},
		Base: s.sesBase, Region: cfg.SESRegion, Bucket: cfg.SESBucket, Folder: ses.Folder(cfg.SESFolder),
		KeyID: cfg.SESAccessKeyID, Secret: secret, Now: s.Now,
	}
}

// objectUID numbers an object by its name, which Amazon never gives to another.
func objectUID(key string) msgUID {
	sum := sha256.Sum256([]byte(key))
	return msgUID(binary.BigEndian.Uint64(sum[:8]) >> 1)
}

func (m *sesSource) answered(err error) error {
	m.lost = err != nil && !errors.As(err, new(*ses.Error)) && !errors.Is(err, ses.ErrGone)
	return err
}

func (m *sesSource) list(ctx context.Context) ([]msgUID, error) {
	objects, err := m.client.List(ctx)
	if m.answered(err) != nil {
		return nil, fmt.Errorf("list: %w", err)
	}
	m.objects = make(map[msgUID]ses.Object, len(objects))
	var out []msgUID
	for _, o := range objects {
		if path.Base(o.Key) == setupNotice {
			if err := m.client.Delete(ctx, o.Key); err != nil {
				slog.Warn("Amazon's setup notice not deleted", "err", err)
			}
			continue
		}
		uid := objectUID(o.Key)
		m.objects[uid] = o
		out = append(out, uid)
	}
	return out, nil
}

// read gives a message's bytes, only the first of one too large to file. found
// is false when it is gone.
func (m *sesSource) read(ctx context.Context, uid msgUID) (raw []byte, o ses.Object, found bool, err error) {
	o, found = m.objects[uid]
	if !found {
		return nil, o, false, nil
	}
	if m.raw != nil && m.rawOf == uid {
		return m.raw, o, true, nil
	}
	want, ask := o.Size, o.Size+1
	if o.Size > limits.MaxUploadBytes {
		want, ask = largeHead, largeHead
	}
	raw, err = m.client.Get(ctx, o.Key, ask)
	if errors.Is(err, ses.ErrGone) {
		return nil, o, false, nil
	}
	if m.answered(err) != nil {
		return nil, o, false, fmt.Errorf("get: %w", err)
	}
	// Get cuts a longer object without saying so.
	if int64(len(raw)) != want {
		return nil, o, false, fmt.Errorf("get: %d bytes of a message listed with %d", len(raw), o.Size)
	}
	return raw, o, true, nil
}

func (m *sesSource) header(ctx context.Context, uid msgUID) ([]byte, int64, bool, error) {
	raw, o, found, err := m.read(ctx, uid)
	m.raw, m.rawOf = raw, uid
	return raw, o.Size, found, err
}

func (m *sesSource) whole(ctx context.Context, uid msgUID) ([]byte, bool, error) {
	raw, o, found, err := m.read(ctx, uid)
	m.raw = nil
	if found && o.Size > limits.MaxUploadBytes {
		return nil, false, errors.New("the message is too large to read whole")
	}
	return raw, found, err
}

// finish deletes a message Archive has taken in. Any other stays in the bucket
// until the bucket's own rule deletes it.
func (m *sesSource) finish(ctx context.Context, uid msgUID, outcome string) error {
	o, ok := m.objects[uid]
	if !ok || (outcome != "held" && !strings.HasPrefix(outcome, "imported ")) {
		return nil
	}
	if err := m.answered(m.client.Delete(ctx, o.Key)); err != nil && !errors.Is(err, ses.ErrGone) {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

func (m *sesSource) alive(context.Context) bool { return !m.lost }

func (m *sesSource) logout() {}

func (m *sesSource) close() error {
	m.client.HTTP.CloseIdleConnections()
	return nil
}

// sesVouches reports whether Amazon's own block vouches for the From domain:
// DMARC passed for exactly that domain or, where DMARC gave no verdict against
// it, a DKIM signature that passed is aligned with it.
func sesVouches(h message.Header, from string) bool {
	v, ok := ses.ReadVerdict(h)
	at := strings.LastIndex(from, "@")
	if !ok || at < 0 {
		return false
	}
	domain := from[at+1:]
	switch v.DMARC {
	case "pass":
		if domain != "" && normalDomain(v.From) == normalDomain(domain) {
			return true
		}
	case "none", "":
	default:
		return false
	}
	for _, d := range v.DKIM {
		if aligned(d, domain) {
			return true
		}
	}
	return false
}

const (
	sesFields = "Fill in the region, the bucket and the key first."
	sesSecret = "Enter the secret access key again."
	sesDenied = "Amazon doesn’t let this access key read or delete the mail in the bucket."
)

// testSES tries the bucket and key of cfg without saving them. A nil secret
// means the saved one, which is only used for the bucket it was saved for.
func (s *Service) testSES(ctx context.Context, cfg settings.Mail, secret *string) error {
	if !cfg.SetUp() {
		return &testError{sesFields, errNotConfigured}
	}
	var key string
	if secret != nil {
		key = *secret
	} else {
		name, host := cfg.Secret()
		var err error
		if key, err = s.Secrets.Use(ctx, name, host); err != nil {
			if st, serr := s.Secrets.Status(ctx, name); serr == nil && !st.Set && errors.Is(err, secrets.ErrNeedsReentry) {
				return &testError{sesFields, err}
			}
			return &testError{sesSecret, err}
		}
	}
	if key == "" {
		return &testError{sesFields, errNotConfigured}
	}
	client := s.sesClient(cfg, key)
	defer client.HTTP.CloseIdleConnections()
	if err := client.Reach(ctx); err != nil {
		return &testError{friendly(cfg, err), err}
	}
	return nil
}

func accessDenied(err error) bool {
	var refused *ses.Error
	return errors.As(err, &refused) && refused.Code == "AccessDenied"
}

// sesFriendly is friendly for an Amazon SES inbox.
func sesFriendly(cfg settings.Mail, err error) string {
	var refused *ses.Error
	switch {
	case errors.Is(err, errNotConfigured):
		if cfg.SetUp() {
			return "Enter the address to accept mail for, then save."
		}
		return sesFields
	case errors.Is(err, secrets.ErrNeedsReentry), errors.Is(err, secrets.ErrHostMismatch):
		return sesSecret
	case errors.As(err, &refused):
		switch refused.Code {
		case "InvalidAccessKeyId":
			return "Amazon doesn’t know this access key ID."
		case "SignatureDoesNotMatch":
			return "This secret access key does not belong to this access key ID."
		case "AccessDenied":
			return "Amazon doesn’t let this access key open the bucket."
		case "NoSuchBucket", "InvalidBucketName":
			return "There is no bucket with this name."
		case ses.ErrRegion:
			return "This bucket is in another region. Check the AWS region."
		}
	case errors.As(err, new(*url.Error)):
		return "Can’t reach Amazon."
	}
	return "The inbox could not be checked. Try again."
}
