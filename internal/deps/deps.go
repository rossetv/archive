//go:build deps

// Package deps pins every third-party module the project uses, so go.mod and
// go.sum are complete before the code that imports them exists. It is only
// built with the deps tag and is never linked into the program.
package deps

import (
	_ "github.com/emersion/go-imap/v2"
	_ "github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-imap/v2/imapserver"
	_ "github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	_ "github.com/emersion/go-message/mail"
	_ "github.com/gen2brain/heic"
	_ "github.com/go-webauthn/webauthn/webauthn"
	_ "github.com/klippa-app/go-pdfium"
	_ "github.com/klippa-app/go-pdfium/webassembly"
	_ "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "github.com/pquerna/otp/totp"
	_ "golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
)
