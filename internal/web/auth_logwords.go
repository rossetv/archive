package web

import (
	"fmt"
	"strconv"
	"strings"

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
	"confirmations":         "Changed the confirmation email settings",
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

// attributeLogWords says what a change to the attributes did, by its action.
var attributeLogWords = map[string]string{
	"add":      "Added an attribute",
	"edit":     "Changed an attribute",
	"delete":   "Deleted an attribute",
	"merge":    "Merged an attribute",
	"put_back": "Put back an attribute",
	"undo":     "Undid a change to an attribute",
	"fill":     "Filled in an attribute",
	"setup":    "Chose which attributes are on",
}

// reprocessLogWords says what was done with a reprocessing, by its action.
var reprocessLogWords = map[string]string{
	"started":    "Started reprocessing documents",
	"stopped":    "Stopped a reprocessing",
	"carried_on": "Carried a reprocessing on",
	"retried":    "Tried documents without an answer again",
	"undone":     "Undid a reprocessing",
}

// refusedWords says why an upload by link was refused.
var refusedWords = map[string]string{
	"unknown, used or expired link":      "the link is unknown, used or expired",
	"file too large":                     "the file is too large",
	"not a PDF, JPEG, PNG or HEIC file":  "not a PDF, JPEG, PNG or HEIC file",
	"no upload right":                    "the account may not upload there",
	"collection gone or not theirs":      "the collection is gone or not theirs",
	"disk nearly full":                   "the disk is nearly full",
	"wrong size":                         "the file is not the size the link was made for",
	"not the file the link was made for": "not the file the link was made for",
	"upload took too long":               "the upload took too long",
	"account off or gone":                "the account is off or gone",
	"upload failed":                      "something went wrong",
	"rate limit":                         "too many tries from one address",
	"too many uploads at once":           "too many uploads were running",
	"link could not be checked":          "something went wrong while checking the link",
	"the sender hung up":                 "the sender hung up before the file was in",
	"Archive stopped during the upload":  "Archive stopped during the upload",
	"the file was sent as a form":        "the file was sent as a form",
}

// countedWords words a line that counts several refusals for one reason.
var countedWords = map[string]string{
	"unknown, used or expired link": "%d uploads with an unknown, used or expired link were refused",
	"rate limit":                    "%d requests from addresses that tried too often were refused",
	"too many uploads at once":      "%d uploads were refused while too many were running",
	"link could not be checked":     "%d uploads whose link could not be checked were refused",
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
		} else if w, ok := reprocessLogWords[str("action")]; ok && str("setting") == "reprocess" {
			what = w
		} else if str("setting") == "taxonomy" {
			what = fmt.Sprintf("Changed the list of %s values (%s)", str("kind"), str("action"))
		} else if w, ok := attributeLogWords[str("action")]; ok && (str("setting") == "attribute" || str("setting") == "attributes") {
			// Settings and Claude record the two spellings.
			what = w
		}
	case seclog.UserChanged:
		if w, ok := userWords[str("action")]; ok {
			what = w
		}
	case seclog.UploadRefused:
		if n, _ := e.Detail["count"].(float64); n > 1 {
			w, ok := countedWords[str("reason")]
			if !ok {
				w = "%d uploads were refused"
			}
			what = fmt.Sprintf(w, int(n))
		}
	case seclog.UploadLinkUsed:
		if dup, _ := e.Detail["duplicate"].(bool); dup {
			what = "Used an upload link for a file already there"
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
	subject, changes := logTarget(e, seesEverything(p)), logChanges(e, p)
	if subject != "" && changes != "" {
		return subject + ": " + changes
	}
	return subject + changes
}

// listedIDs is how many documents a line of the log names one by one.
const listedIDs = 10

// listedDocuments says how many documents an entry is about and which.
func listedDocuments(count int, ids any) string {
	all, _ := ids.([]any)
	var named []string
	for _, id := range all[:min(len(all), listedIDs)] {
		n, _ := id.(float64)
		named = append(named, strconv.Itoa(int(n)))
	}
	out := plural(count, "document", "documents") + ": " + strings.Join(named, ", ")
	if more := len(all) - listedIDs; more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}

func logTarget(e seclog.Entry, seesAll bool) string {
	str := func(key string) string { s, _ := e.Detail[key].(string); return s }
	num := func(key string) int { n, _ := e.Detail[key].(float64); return int(n) }
	// Counts, ids and list value names may come from documents the reader cannot see.
	if !seesAll && (e.Kind == seclog.DeletedForever || e.Kind == seclog.TrashEmptied || e.Kind == seclog.TrashAgreed || e.Kind == seclog.TrashAskedAgain || e.Kind == seclog.UploadLinkUsed || e.Detail["setting"] == "taxonomy") {
		return ""
	}
	switch e.Kind {
	case seclog.SignInFailed: // the email tried is who, not what
		return ""
	case seclog.UploadLinkUsed:
		if n := num("document_id"); n > 0 {
			return fmt.Sprintf("document %d", n)
		}
	case seclog.DocumentCopied:
		to := str("app") + ", " + str("result")
		// Which document is for those who see them all.
		if !seesAll {
			return "to " + to
		}
		return fmt.Sprintf("document %d to %s", num("document_id"), to)
	case seclog.UploadRefused:
		why, ok := refusedWords[str("reason")]
		if !ok {
			why = "it could not be accepted"
		}
		// A counted line's wording already says why, where there is wording for it.
		if num("count") > 1 {
			if _, said := countedWords[str("reason")]; said {
				why = ""
			}
			if e.Detail["many_addresses"] == true {
				why = strings.TrimPrefix(why+", from more than one address", ", ")
			}
		}
		return why
	case seclog.DeletedForever:
		if n := num("document"); n > 0 {
			return fmt.Sprintf("document %d", n)
		}
	case seclog.TrashEmptied:
		if _, ok := e.Detail["count"]; ok {
			return plural(num("count"), "document", "documents")
		}
	case seclog.TrashAgreed, seclog.TrashAskedAgain:
		return listedDocuments(num("count"), e.Detail["ids"])
	case seclog.SettingChanged:
		if str("setting") == "reprocess" && str("figure") != "" {
			return str("name") + ", " + str("figure")
		}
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
