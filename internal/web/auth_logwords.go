package web

import (
	"fmt"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/seclog"
)

// settingWords says which setting a setting_changed entry is about.
var settingWords = map[string]string{
	"signin":                "Changed the sign-in settings",
	"ai":                    "Changed the AI settings",
	"mail":                  "Changed the email inbox settings",
	"rules":                 "Changed the filing rules",
	"collections":           "Changed the collections",
	"collection_rules":      "Changed the collection rules",
	"trusted_proxies":       "Changed the trusted proxy settings",
	"claude_client_revoked": "Removed a Claude connection",
}

// userWords says what a user_changed entry did.
var userWords = map[string]string{ //nolint:gosec // wording, not credentials
	"created":       "Added a user",
	"updated":       "Changed a user",
	"deleted":       "Removed a user",
	"invited":       "Invited someone",
	"passkey_link":  "Made a passkey link",
	"group_created": "Added a group",
	"group_updated": "Changed a group",
	"group_deleted": "Removed a group",
}

// logWords gives the screen's group and wording for a stored entry: the
// kind's own, made specific by what the entry's detail names.
func logWords(e seclog.Entry) (group, what string) {
	k, ok := logKinds[e.Kind]
	if !ok {
		k = [2]string{"settings", e.Kind}
	}
	group, what = k[0], k[1]
	str := func(key string) string { s, _ := e.Detail[key].(string); return s }
	switch e.Kind {
	case seclog.SettingChanged:
		if w, ok := settingWords[str("setting")]; ok {
			what = w
		} else if str("setting") == "taxonomy" {
			what = fmt.Sprintf("Changed the list of %s values (%s)", str("kind"), str("action"))
		}
	case seclog.UserChanged:
		if w, ok := userWords[str("action")]; ok {
			what = w
		}
	case seclog.SignIn:
		if str("kind") == auth.KindRecovery {
			what = "Signed in with a recovery link"
		}
	case seclog.SignInFailed:
		if n, _ := e.Detail["count"].(float64); n > 1 {
			what = fmt.Sprintf("%s (%d times)", what, int(n))
		}
	}
	return group, what
}
