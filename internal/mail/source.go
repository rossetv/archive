package mail

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/rossetv/archive/internal/settings"
)

// msgUID numbers a message within one inbox and numbering.
type msgUID int64

// source is where mail is read from.
type source interface {
	// list returns every message waiting or an error, never a part: what it
	// leaves out is forgotten.
	list(ctx context.Context) ([]msgUID, error)
	// header reads a message's header and the size of the whole message. found is
	// false when the message is gone.
	header(ctx context.Context, uid msgUID) (raw []byte, size int64, found bool, err error)
	// whole reads a whole message; found is false when it is gone.
	whole(ctx context.Context, uid msgUID) (raw []byte, found bool, err error)
	// finish puts away a message whose outcome is recorded.
	finish(ctx context.Context, uid msgUID, outcome string) error
	// alive reports whether the connection still answers.
	alive(ctx context.Context) bool
	// logout says goodbye to the server; close lets go of the connection.
	logout()
	close() error
}

// inbox is a source opened for one check or one message.
type inbox struct {
	source
	cfg settings.Mail
	// box and uv say, in mail_seen, what the numbers of its messages belong to.
	box string
	uv  uint32
}

// imapSource reads a mailbox whose read folder is selected.
type imapSource struct {
	c   *imapclient.Client
	cfg settings.Mail
	// release drops the hook that closes c when the context ends.
	release func() bool
}

func imapInbox(c *imapclient.Client, cfg settings.Mail, uv uint32, release func() bool) *inbox {
	return &inbox{source: &imapSource{c, cfg, release}, cfg: cfg, box: mailboxKey(cfg), uv: uv}
}

func (m *imapSource) logout() { _ = m.c.Logout().Wait() }

func (m *imapSource) close() error {
	err := m.c.Close()
	m.release()
	return err
}

func (m *imapSource) alive(context.Context) bool { return m.c.Noop().Wait() == nil }

// list searches server-side; handle confirms each message by parsing.
func (m *imapSource) list(context.Context) ([]msgUID, error) {
	var crit *imap.SearchCriteria
	notDeleted := []imap.Flag{imap.FlagDeleted}
	for _, a := range m.cfg.AcceptAddresses {
		for _, k := range addressKeys {
			f := imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: k, Value: a}}}
			if crit == nil {
				crit = &f
				continue
			}
			crit = &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{*crit, f}}}
		}
	}
	// Without MOVE a processed message stays in the folder flagged deleted.
	crit.NotFlag = notDeleted
	data, err := m.c.UIDSearch(crit, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	// AllUIDs panics on an answer holding "*".
	if set, ok := data.All.(imap.UIDSet); ok && set.Dynamic() {
		return nil, errors.New(`search: the server answered with "*"`)
	}
	var out []msgUID
	for _, u := range data.AllUIDs() {
		out = append(out, msgUID(u))
	}
	return out, nil
}

func (m *imapSource) header(_ context.Context, uid msgUID) ([]byte, int64, bool, error) {
	return m.fetch(uid, &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true})
}

func (m *imapSource) whole(_ context.Context, uid msgUID) ([]byte, bool, error) {
	raw, _, found, err := m.fetch(uid, &imap.FetchItemBodySection{Peek: true})
	return raw, found, err
}

func (m *imapSource) fetch(uid msgUID, sec *imap.FetchItemBodySection) ([]byte, int64, bool, error) {
	opts := &imap.FetchOptions{UID: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{sec}}
	msgs, err := m.c.Fetch(imap.UIDSetNum(imap.UID(uid)), opts).Collect()
	if err != nil {
		return nil, 0, false, fmt.Errorf("fetch: %w", err)
	}
	if len(msgs) == 0 {
		return nil, 0, false, nil
	}
	return msgs[0].FindBodySection(sec), msgs[0].RFC822Size, true, nil
}

// finish moves the message to the processed folder, whatever became of it.
func (m *imapSource) finish(_ context.Context, uid msgUID, _ string) error {
	// Moving a message into the folder it is in would give it a new UID, and it would be read again.
	if m.cfg.ProcessedFolder == "" || sameFolder(m.cfg.ProcessedFolder, readFolder(m.cfg)) {
		return nil
	}
	return m.move(imap.UID(uid), m.cfg.ProcessedFolder)
}

func (m *imapSource) move(uid imap.UID, dest string) error {
	list, err := m.c.List("", dest, nil).Collect()
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if len(list) == 0 {
		if err := m.c.Create(dest, nil).Wait(); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}
	set := imap.UIDSetNum(uid)
	if m.c.Caps().Has(imap.CapMove) {
		if _, err := m.c.Move(set, dest).Wait(); err != nil {
			return fmt.Errorf("move: %w", err)
		}
		return nil
	}
	if _, err := m.c.Copy(set, dest).Wait(); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	flags := &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}
	if err := m.c.Store(set, flags, nil).Close(); err != nil {
		return fmt.Errorf("flag deleted: %w", err)
	}
	// Without UIDPLUS a plain expunge would remove other flagged messages; leave this one flagged.
	if m.c.Caps().Has(imap.CapUIDPlus) {
		if err := m.c.UIDExpunge(set).Close(); err != nil {
			return fmt.Errorf("expunge: %w", err)
		}
	}
	return nil
}
