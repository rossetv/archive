package web

import (
	"fmt"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// settingWords says which setting a setting_changed entry is about.
var settingWords = map[string]string{
	"signin":                "Changed the sign-in settings",
	"ai":                    "Changed the AI settings",
	"mail":                  "Changed the email inbox settings",
	"rules":                 "Changed the classification rules",
	"collections":           "Changed the collections",
	"collection_rules":      "Changed the collection rules",
	"trusted_proxies":       "Changed the trusted proxy settings",
	"claude_client_revoked": "Removed a Claude connection",
}

// userWords says what a user_changed entry did.
var userWords = map[string]string{ //nolint:gosec // wording, not credentials
	"created":          "Added a user",
	"updated":          "Changed a user",
	"deleted":          "Removed a user",
	"invited":          "Invited someone",
	"joined":           "Joined from an invite",
	"invite_cancelled": "Cancelled an invite",
	"invite_renewed":   "Renewed an invite",
	"passkey_link":     "Made a passkey link",
	"group_created":    "Added a group",
	"group_updated":    "Changed a group",
	"group_deleted":    "Removed a group",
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
		if tested, _ := e.Detail["tested"].(bool); tested {
			what = "Tried the mail connection with weaker security"
		} else if w, ok := settingWords[str("setting")]; ok {
			what = w
		} else if str("setting") == "taxonomy" {
			what = fmt.Sprintf("Changed the list of %s values (%s)", str("kind"), str("action"))
		}
	case seclog.UserChanged:
		if w, ok := userWords[str("action")]; ok {
			what = w
		}
	case seclog.HeldAccepted:
		if kept, _ := e.Detail["kept"].(bool); kept {
			what = "Tried to file held mail, but nothing was filed"
			if allowed, _ := e.Detail["allowed_sender"].(bool); allowed {
				what = "Allowed a sender, but nothing was filed from the held mail"
			}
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
	if byClaude(e) {
		what += " by Claude"
	}
	return group, what
}

func byClaude(e seclog.Entry) bool { return e.Detail["actor"] == "Claude" }

// logSubject says who or what an entry's action was done to and what it
// changed, as p may read it, or "".
func logSubject(e seclog.Entry, p authz.Principal) string {
	subject, changes := logTarget(e, p.AllCollections), logChanges(e, p)
	if subject != "" && changes != "" {
		return subject + ": " + changes
	}
	return subject + changes
}

func logTarget(e seclog.Entry, allCollections bool) string {
	str := func(key string) string { s, _ := e.Detail[key].(string); return s }
	num := func(key string) int { n, _ := e.Detail[key].(float64); return int(n) }
	// Counts, ids and list value names may come from documents the reader cannot see.
	if !allCollections && (e.Kind == seclog.DeletedForever || e.Kind == seclog.TrashEmptied || e.Detail["setting"] == "taxonomy") {
		return ""
	}
	switch e.Kind {
	case seclog.SignInFailed: // the email tried is who, not what
		return ""
	case seclog.DeletedForever:
		if n := num("document"); n > 0 {
			return fmt.Sprintf("document %d", n)
		}
	case seclog.TrashEmptied:
		if _, ok := e.Detail["count"]; ok {
			return plural(num("count"), "document", "documents")
		}
	case seclog.SettingChanged:
		if str("setting") == "signin" {
			switch str("mode") {
			case settings.ModeCloudflare:
				return "Cloudflare Access"
			case settings.ModeDirect:
				return "Archive's own sign-in"
			}
		}
	}
	name, from, into := str("name"), str("from"), str("into")
	switch {
	case from != "" && name != "":
		return from + " → " + name
	case name != "" && into != "":
		return name + " → " + into
	case name != "":
		return name
	}
	return str("email")
}
