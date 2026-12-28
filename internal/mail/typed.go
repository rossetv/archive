package mail

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// TestConfig tries cfg without saving it: for a mailbox the login, the read
// folder and the folder processed mail is moved to, for a bucket the listing of
// one object. A nil password means the saved secret of cfg's kind, which is only
// ever sent where it was saved for. The note says what is worth knowing about
// settings that work. It is not a check of the saved inbox.
func (s *Service) TestConfig(ctx context.Context, cfg settings.Mail, password *string) (note string, err error) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if cfg.IsSES() {
		return "", s.testSES(ctx, cfg, password)
	}
	var pw string
	if password != nil {
		pw = *password
	} else if pw, err = s.Secrets.Use(ctx, secrets.MailPassword, cfg.Host); errors.Is(err, secrets.ErrHostMismatch) {
		return "", &testError{"The saved password is for another server. Enter the password for this one.", err}
	} else if err != nil {
		return "", &testError{"Enter the mail password.", err}
	}
	note, err = s.tryMailbox(ctx, cfg, pw)
	if err != nil {
		return "", &testError{friendly(cfg, err), err}
	}
	return note, nil
}

func (s *Service) tryMailbox(ctx context.Context, cfg settings.Mail, password string) (string, error) {
	addr, err := mailAddr(cfg)
	if err != nil {
		return "", err
	}
	c, stop, err := s.dial(ctx, cfg.Security, addr)
	if err != nil {
		return "", &stepError{"connect", err}
	}
	defer func() { _ = c.Close() }()
	defer stop()
	if err := c.Login(cfg.Username, password).Wait(); err != nil {
		return "", &stepError{"login", err}
	}
	folder := readFolder(cfg)
	if _, err := c.Select(folder, nil).Wait(); err != nil {
		return "", &stepError{"select " + strconv.Quote(folder), err}
	}
	var note string
	if dest := cfg.ProcessedFolder; dest != "" && !sameFolder(dest, folder) {
		list, err := c.List("", dest, nil).Collect()
		if err != nil {
			return "", &stepError{"list " + strconv.Quote(dest), err}
		}
		if len(list) == 0 {
			note = fmt.Sprintf("There is no folder %q yet. Archive makes it when it first moves mail there, so check the spelling.", dest)
		}
	}
	_ = c.Logout().Wait()
	return note, nil
}
