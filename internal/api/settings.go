package api

// All settings endpoints need manage_settings unless said otherwise; users
// and groups need manage_users.
//
// Some answers carry a "version" of what was read, to send back with the
// change: it is then refused, 409 with "stale": true, if that has changed
// since. The field is optional. Without it a change that would drop a stored
// collection, rule, email sender or group membership is refused the same way;
// other settings are simply replaced.

// Gateway is the single sign-on gateway's details.
type Gateway struct {
	TeamName  string   `json:"team_name"`
	Audiences []string `json:"audiences"`
}

// SigninSettings is the body of GET and PUT /api/settings/signin (the PUT
// response is the saved value). Mode is "own" or "sso". Changing the mode
// signs everyone else out. POST /api/settings/signin/test checks the
// saved gateway (no body), or the values in a SigninSettings body before they
// are saved, and answers TestResult. PublicURL is the address people
// reach Archive at (an origin such as https://archive.example.com); passkeys
// and the Claude connector need it. On PUT, leaving it out keeps the saved one.
type SigninSettings struct {
	Mode         string  `json:"mode"`
	Gateway      Gateway `json:"gateway"`
	Passkeys     bool    `json:"passkeys"`
	PasswordCode bool    `json:"password_code"`
	SessionDays  int     `json:"session_days"`
	PublicURL    string  `json:"public_url"`
	// AllowLoopbackRedirects lets Claude clients that listen on this machine
	// (Claude Code) connect; off by default.
	AllowLoopbackRedirects bool `json:"allow_loopback_redirects"`
	// Version stands for the settings as read: a PUT or a check naming another is
	// refused. Without it the values are saved as sent.
	Version string `json:"version,omitempty"`
}

// Group is a set of permissions and collections. Perms are authz names.
type Group struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	Perms          []string `json:"perms"`
	AllCollections bool     `json:"all_collections"`
	Collections    []Ref    `json:"collections"`
	Members        int      `json:"members"`
	// ForInvite marks a group made for an invite, which is removed once nobody
	// is in it and no invite names it, unless someone has changed it since.
	ForInvite bool `json:"for_invite,omitempty"`
	// Version stands for the group as read; see GroupRequest.
	Version string `json:"version"`
	// InvitesEnded is set on the answer to a change that ended pending invites.
	InvitesEnded int `json:"invites_ended,omitempty"`
}

// GroupsResponse answers GET /api/groups. POST /api/groups (GroupRequest)
// answers Group; PATCH /api/groups/{id} (GroupRequest) answers Group;
// DELETE /api/groups/{id} answers 204, or InvitesEndedResponse.
type GroupsResponse struct {
	Groups []Group `json:"groups"`
	// Collections are those the caller may give a group, for people who
	// cannot read the collection list.
	Collections []Ref `json:"collections,omitempty"`
}

// GroupRequest is the body of POST and PATCH /api/groups.
type GroupRequest struct {
	Name           string   `json:"name"`
	Perms          []string `json:"perms"`
	AllCollections bool     `json:"all_collections"`
	CollectionIDs  []int64  `json:"collection_ids"`
	// ForInvite, on a new group, has it go with its invite if nobody joins it.
	ForInvite bool `json:"for_invite,omitempty"`
	// Version is the one the group was read with: a PATCH naming another is
	// refused. Without it a PATCH may not take a collection away.
	Version string `json:"version,omitempty"`
	// EndSignIn is as on UserRequest.
	EndSignIn bool `json:"end_sign_in,omitempty"`
}

// ManagedUser is a person on the users page. Signin is "passkey",
// "password", "needs_setup" (a password whose authenticator code can no longer
// be read and must be set up again), "needs_link" (a change of access ended how
// they signed in, so they wait for a new recovery link) or "none" (invited, or
// signed in by a gateway).
type ManagedUser struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Initials string `json:"initials"`
	Groups   []Ref  `json:"groups"`
	Signin   string `json:"signin"`
	Invited  bool   `json:"invited"`
	// MayUpload is told by the list of people: whether documents can be filed as this one.
	MayUpload  bool   `json:"may_upload,omitempty"`
	LastSeenAt string `json:"last_seen_at,omitempty"`
	// Senders are the addresses whose mail is filed as this person, told to
	// someone who may also manage settings.
	Senders []string `json:"senders,omitempty"`
	// InvitesEnded is set on the answer to a change that ended pending invites.
	InvitesEnded int `json:"invites_ended,omitempty"`
	// GroupsDeleted names the groups made for an invite that the change left
	// empty and removed.
	GroupsDeleted []string `json:"groups_deleted,omitempty"`
	// Version stands for the name and groups as read; see UserRequest.
	Version string `json:"version"`
}

// InvitesEndedResponse says how many pending invites a removal ended; they stay
// listed and can be renewed.
type InvitesEndedResponse struct {
	InvitesEnded int `json:"invites_ended,omitempty"`
}

// UsersResponse answers GET /api/users. POST /api/users and
// PATCH /api/users/{id} (UserRequest) answer ManagedUser; DELETE
// /api/users/{id} answers 204, or InvitesEndedResponse (the last admin is
// refused with 409). A person
// who owns documents is disabled instead of erased: they can no longer sign
// in or appear in lists, and their documents stay.
type UsersResponse struct {
	Users []ManagedUser `json:"users"`
}

// UserRequest is the body of POST and PATCH /api/users.
type UserRequest struct {
	Name     string  `json:"name"`
	Email    string  `json:"email"`
	GroupIDs []int64 `json:"group_ids"`
	// Version is the one the person was read with: a PATCH naming another is
	// refused. Without it a PATCH may not take a group away.
	Version string `json:"version,omitempty"`
	// EndSignIn allows a PATCH to end ways to sign in that have to be set up
	// anew after it. Without it such a PATCH is refused with 409, "new_sign_in"
	// true and an error that names the people.
	EndSignIn bool `json:"end_sign_in,omitempty"`
}

// InviteRequest is the body of POST /api/invites.
type InviteRequest struct {
	Name     string  `json:"name"`
	Email    string  `json:"email"`
	GroupIDs []int64 `json:"group_ids"`
}

// LinkResponse answers POST /api/invites and POST /api/users/{id}/passkey-link:
// a one-time link to hand to the person.
type LinkResponse struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
}

// AIStep picks the provider and model for one step.
type AIStep struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Name is what the provider called the model when last listed, to show it by.
	// It is in answers alone: a request's is ignored.
	Name string `json:"name,omitempty"`
}

// Reindex reports the background rebuild of the meaning-search index.
type Reindex struct {
	Running bool `json:"running"`
	Percent int  `json:"percent"`
}

// AISettingsResponse answers GET /api/settings/ai and PUT /api/settings/ai.
type AISettingsResponse struct {
	AnthropicKey SecretStatus `json:"anthropic_key"`
	OpenAIKey    SecretStatus `json:"openai_key"`
	Read         AIStep       `json:"read"`
	Classify     AIStep       `json:"classify"`
	Embed        AIStep       `json:"embed"`
	Reindex      Reindex      `json:"reindex"`
	// Restarted is set when this save started stopped documents again.
	Restarted *Restarted `json:"restarted,omitempty"`
	// Version stands for the steps as read; see AISettingsRequest.
	Version string `json:"version"`
}

// AISettingsRequest is the body of PUT /api/settings/ai. Keys use omitzero.
type AISettingsRequest struct {
	AnthropicKey SecretUpdate `json:"anthropic_key,omitzero"`
	OpenAIKey    SecretUpdate `json:"openai_key,omitzero"`
	Read         AIStep       `json:"read"`
	Classify     AIStep       `json:"classify"`
	Embed        AIStep       `json:"embed"`
	// Version is the one the steps were read with: a PUT of steps naming
	// another is refused.
	Version string `json:"version,omitempty"`
}

// AITestRequest is the body of POST /api/settings/ai/test; the answer is a
// TestResult. Provider is "anthropic" or "openai". With Key, that key is tried
// in place of the saved one and nothing is changed; a null or empty one is refused.
type AITestRequest struct {
	Provider string       `json:"provider"`
	Key      SecretUpdate `json:"key,omitzero"`
}

// Model is a model a provider offers. Purposes are read, classify, embed.
type Model struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Purposes []string `json:"purposes"`
	// Recommended marks the models to suggest first.
	Recommended bool `json:"recommended,omitempty"`
}

// AITryRequest is the body of POST /api/settings/ai/try, which sends one small
// request with the saved key and answers TestResult. Step is "read",
// "classify" or "embed".
type AITryRequest struct {
	Step     string `json:"step"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// ModelsResponse answers GET /api/ai/models?provider.
type ModelsResponse struct {
	Provider string  `json:"provider"`
	Models   []Model `json:"models"`
}

// FilingRule is one classification rule. ID is absent from a new one.
type FilingRule struct {
	ID   int64  `json:"id,omitempty"`
	Text string `json:"text"`
}

// RulesResponse answers GET /api/rules. Rules are in order, and where two
// disagree the one nearer the top wins; Defaults are the wordings the app ships
// with, to put back.
type RulesResponse struct {
	Rules     []FilingRule `json:"rules"`
	Defaults  []string     `json:"defaults"`
	Max       int          `json:"max"`
	MaxLength int          `json:"max_length"`
	// Version stands for the rules as read; see RulesRequest.
	Version string `json:"version"`
	// Added is the id of the rule POST /api/rules/add put at the top.
	Added int64 `json:"added,omitempty"`
}

// AddRuleRequest is the body of POST /api/rules/add, which puts one rule at the
// top and answers RulesResponse. It is refused 409 as RulesRequest is when
// Version is old, and 409 "full" when the list has Max rules.
type AddRuleRequest struct {
	Text    string `json:"text"`
	Version string `json:"version"`
}

// RulesRequest is the body of PUT /api/rules; the answer is RulesResponse. It is
// the whole list: a stored rule it leaves out is deleted.
type RulesRequest struct {
	Rules []FilingRule `json:"rules"`
	// Version is the one the rules were read with: a PUT without it, or naming
	// another, is refused.
	Version string `json:"version"`
}

// Collection is a collection and who sees it (group names).
type Collection struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	SeenBy    []string `json:"seen_by"`
	Documents int      `json:"documents"`
	// InTrash counts those in the Trash, which Documents leaves out.
	InTrash int `json:"in_trash,omitempty"`
}

// CollectionsResponse answers GET /api/collections and PUT /api/collections.
// The collection list is open to anyone who can view (names only for their
// own, and DefaultID is 0 when the default is not one of them); the rest of the
// detail needs manage_settings.
type CollectionsResponse struct {
	Collections []Collection `json:"collections"`
	DefaultID   int64        `json:"default_id"`
	// Version stands for the collections, their rules and who sees them, as
	// read; see CollectionsRequest and CollectionRulesRequest.
	Version string `json:"version"`
}

// CollectionInput is one collection in a PUT. A missing ID creates it;
// collections left out are deleted only when empty, and only with Version.
type CollectionInput struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// CollectionsRequest is the body of PUT /api/collections. DefaultID must be
// an existing collection, or 0 to leave a default the caller is not given.
type CollectionsRequest struct {
	Collections []CollectionInput `json:"collections"`
	DefaultID   int64             `json:"default_id"`
	// Version is the one the collections were read with: a PUT naming another
	// is refused. Without it a PUT may add and rename, but removes nothing.
	Version string `json:"version,omitempty"`
}

// CollectionRule sends documents to a collection. Kind is "recipient" (Value
// is the address received at), "uploader" (User set), "ai" (Value is the
// plain-language rule) or "sender" (Value is the mail's From address, or
// "*@domain"). Rules are checked in order; the first match wins.
type CollectionRule struct {
	Kind       string `json:"kind"`
	Value      string `json:"value,omitempty"`
	User       *Ref   `json:"user,omitempty"`
	Collection Ref    `json:"collection"`
	// UserRemoved means User can no longer be chosen in a saved rule.
	UserRemoved bool `json:"user_removed,omitempty"`
}

// CollectionRulesResponse answers GET /api/collection-rules and
// PUT /api/collection-rules.
type CollectionRulesResponse struct {
	Rules []CollectionRule `json:"rules"`
	// Version is the one CollectionsResponse carries.
	Version string `json:"version"`
}

// CollectionRuleInput is one rule in a PUT.
type CollectionRuleInput struct {
	Kind         string `json:"kind"`
	Value        string `json:"value,omitempty"`
	UserID       int64  `json:"user_id,omitempty"`
	CollectionID int64  `json:"collection_id"`
}

// CollectionRulesRequest is the body of PUT /api/collection-rules, in order.
type CollectionRulesRequest struct {
	Rules []CollectionRuleInput `json:"rules"`
	// Version is the one the rules were read with: a PUT naming another is
	// refused. Without it every stored rule must still be in Rules.
	Version string `json:"version,omitempty"`
}

// MailStatus is the inbox's connection state. State is "ok", "error" or
// "unconfigured".
type MailStatus struct {
	State         string `json:"state"`
	Message       string `json:"message"`
	CheckedAt     string `json:"checked_at,omitempty"`
	MessagesToday int    `json:"messages_today"`
	// ChecksBegun and ChecksDone number the latest check to begin and to finish,
	// so that the end of one asked for can be told; Read counts what it handled.
	ChecksBegun int `json:"checks_begun,omitempty"`
	ChecksDone  int `json:"checks_done,omitempty"`
	Read        int `json:"read,omitempty"`
}

// SkippedMail is mail the inbox saw and did not file: too large, an
// attachment type that is not accepted, held mail that expired, and so on.
type SkippedMail struct {
	At      string `json:"at"`
	From    string `json:"from"`
	Subject string `json:"subject"`
	Outcome string `json:"outcome"`
}

// AllowedSender is an address allowed to mail in and the user it files as.
type AllowedSender struct {
	Address string `json:"address"`
	User    Ref    `json:"user"`
}

// MailSettingsResponse answers GET /api/settings/mail and PUT
// /api/settings/mail.
type MailSettingsResponse struct {
	// Kind is "imap" or "ses". Region, Bucket, Folder, AccessKeyID and
	// SecretKey are those of an Amazon SES inbox.
	Kind        string       `json:"kind"`
	Region      string       `json:"region"`
	Bucket      string       `json:"bucket"`
	Folder      string       `json:"folder"`
	AccessKeyID string       `json:"access_key_id"`
	SecretKey   SecretStatus `json:"secret_key"`
	// Confirmations is true while confirmation emails are on and can be sent.
	Confirmations              bool            `json:"confirmations"`
	Status                     MailStatus      `json:"status"`
	Server                     string          `json:"server"`
	Port                       int             `json:"port"`
	Login                      string          `json:"login"`
	Password                   SecretStatus    `json:"password"`
	AcceptFor                  string          `json:"accept_for"`
	SESAcceptFor               string          `json:"ses_accept_for"`
	ReadFolder                 string          `json:"read_folder"`
	ProcessedFolder            string          `json:"processed_folder"`
	RequireAuthenticatedSender bool            `json:"require_authenticated_sender"`
	TrustedAuthservID          string          `json:"trusted_authserv_id"`
	Senders                    []AllowedSender `json:"senders"`
	// Security is "tls", "starttls" or "none".
	Security        string `json:"security"`
	IntervalMinutes int    `json:"interval_minutes"`
	// LastCheckAt is when the mailbox was last checked, whether or not it
	// worked; empty before the first check.
	LastCheckAt string `json:"last_check_at"`
	// RecentSkipped is mail left unfiled in the last 7 days, at most 20: losses
	// first, then mail with nothing attached, each newest first.
	RecentSkipped []SkippedMail `json:"recent_skipped"`
	// RecentSkippedMore counts the entries RecentSkipped leaves out.
	RecentSkippedMore int `json:"recent_skipped_more,omitempty"`
	// Version stands for the settings and Senders as read; see MailSettingsRequest.
	Version string `json:"version"`
}

// AllowedSenderInput is one allow-list entry in a PUT.
type AllowedSenderInput struct {
	Address string `json:"address"`
	UserID  int64  `json:"user_id"`
}

// MailSettingsRequest is the body of PUT /api/settings/mail. The sender list
// replaces the saved one. POST /api/settings/mail/test tries the saved
// mailbox (no body), or the values in a MailSettingsRequest body before they
// are saved, and answers TestResult. POST /api/settings/mail/poll (no body) asks for a check of the
// mailbox now and answers 204 without waiting for it.
type MailSettingsRequest struct {
	// Kind is "imap" or "ses"; left out means "imap". A PUT saves the fields of
	// that kind and keeps the other's as they are.
	Kind                       string               `json:"kind,omitempty"`
	Region                     string               `json:"region,omitempty"`
	Bucket                     string               `json:"bucket,omitempty"`
	Folder                     string               `json:"folder,omitempty"`
	AccessKeyID                string               `json:"access_key_id,omitempty"`
	SecretKey                  SecretUpdate         `json:"secret_key,omitzero"`
	Server                     string               `json:"server"`
	Port                       int                  `json:"port"`
	Login                      string               `json:"login"`
	Password                   SecretUpdate         `json:"password,omitzero"`
	AcceptFor                  string               `json:"accept_for"`
	ReadFolder                 string               `json:"read_folder"`
	ProcessedFolder            string               `json:"processed_folder"`
	RequireAuthenticatedSender bool                 `json:"require_authenticated_sender"`
	TrustedAuthservID          string               `json:"trusted_authserv_id"`
	Senders                    []AllowedSenderInput `json:"senders"`
	// Security is "tls", "starttls" or "none"; "none" sends the password
	// unencrypted and is never chosen for the admin. Empty picks "starttls"
	// for port 143 and "tls" otherwise.
	Security string `json:"security"`
	// IntervalMinutes is how often the mailbox is checked, 5 to 1440; 0 keeps
	// the saved value.
	IntervalMinutes int `json:"interval_minutes"`
	// Version is the one the page was read with: a PUT naming another is
	// refused. Without it every saved sender must still be in Senders.
	Version string `json:"version,omitempty"`
}

// ConfirmationSettingsResponse answers GET and PUT /api/settings/confirmations.
// Security is "tls", "starttls" or "none".
type ConfirmationSettingsResponse struct {
	On       bool         `json:"on"`
	Server   string       `json:"server"`
	Port     int          `json:"port"`
	Security string       `json:"security"`
	Login    string       `json:"login"`
	From     string       `json:"from"`
	Password SecretStatus `json:"password"`
	// PublicAddress says Archive's public address is set; without it nothing is sent.
	PublicAddress bool `json:"public_address"`
	// Problem is what last kept an email from being sent, until one gets through.
	Problem *ConfirmationProblem `json:"problem,omitempty"`
	Version string               `json:"version"`
}

// ConfirmationProblem is why and when a confirmation email could not be sent.
type ConfirmationProblem struct {
	At      string `json:"at"`
	Message string `json:"message"`
}

// ConfirmationSettingsRequest is the body of PUT /api/settings/confirmations.
// POST /api/settings/confirmations/test sends a test email to whoever is signed
// in, with the saved settings (no body) or those in such a body, and answers
// TestResult.
type ConfirmationSettingsRequest struct {
	On       bool         `json:"on"`
	Server   string       `json:"server"`
	Port     int          `json:"port"`
	Security string       `json:"security"`
	Login    string       `json:"login"`
	From     string       `json:"from"`
	Password SecretUpdate `json:"password,omitzero"`
	// Version is the one the page was read with: a PUT naming another is refused.
	Version string `json:"version,omitempty"`
}

// TaxonomyResponse answers GET /api/taxonomy/{kind} (kind sender, type, tag,
// person or an attribute's key; perm manage_settings), values by use, most used
// first.
type TaxonomyResponse struct {
	Kind   string  `json:"kind"`
	Values []Value `json:"values"`
}

// ImpactResponse answers GET /api/taxonomy/{kind}/{id}/impact: what rename,
// merge or delete would do. Samples are a few titles of affected documents.
type ImpactResponse struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Documents int      `json:"documents"`
	Samples   []string `json:"samples"`
	// InTrash counts affected documents in the Trash, which Documents leaves out.
	InTrash int `json:"in_trash,omitempty"`
}

// RenameRequest is the body of POST /api/taxonomy/{kind}/{id}/rename. It
// answers Value; a name that exists is a 409 telling to merge instead. It is
// also the body of POST and DELETE /api/taxonomy/{kind}/{id}/names (the other
// names of a value) and of POST .../own-name, where "" goes back to the
// sender's name.
type RenameRequest struct {
	Name string `json:"name"`
}

// ValueIDRequest is the body of POST and DELETE
// /api/taxonomy/{kind}/{id}/ids, which adds or removes an account's ID.
type ValueIDRequest struct {
	ID string `json:"id"`
}

// IDRefusal is the 409 body of DELETE /api/taxonomy/{kind}/{id}/ids for an ID
// that documents on the account print: Impact is those the reader may be told
// of. With ?confirm=1 they move to a new account that has this ID alone.
type IDRefusal struct {
	Error  string         `json:"error"`
	Impact ImpactResponse `json:"impact"`
}

// MergeRequest is the body of POST /api/taxonomy/{kind}/{id}/merge: the value
// is folded into IntoID. It answers Value (the survivor).
// DELETE /api/taxonomy/{kind}/{id} answers 204 and clears the value from
// its documents.
type MergeRequest struct {
	IntoID int64 `json:"into_id"`
}

// ValuesRequest is the body of POST /api/taxonomy/{kind}/impact, which answers
// ImpactResponse for the values together, with no id or name, and of POST
// /api/taxonomy/{kind}/delete, which answers 204 and deletes all or none.
type ValuesRequest struct {
	IDs []int64 `json:"ids"`
}

// MergeValuesRequest is the body of POST /api/taxonomy/{kind}/merge: the values
// are folded into IntoID, all or none. It answers Value (the survivor).
type MergeValuesRequest struct {
	IDs    []int64 `json:"ids"`
	IntoID int64   `json:"into_id"`
}

// ConnectorClient is a connected Claude. User is who it acts as.
type ConnectorClient struct {
	ID         int64  `json:"id"`
	User       Ref    `json:"user"`
	Since      string `json:"since"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// ConnectorActivity is one recent thing Claude did.
type ConnectorActivity struct {
	At   string `json:"at"`
	What string `json:"what"`
	For  string `json:"for"`
	// ForID is absent where it was for no account.
	ForID int64 `json:"for_id,omitempty"`
}

// ConnectorResponse answers GET /api/connector (perm manage_settings).
// DELETE /api/connector/clients/{id} revokes one, and
// DELETE /api/connector/clients/{id}/users/{user} one person's use of it (204).
type ConnectorResponse struct {
	// URL is empty until a public address is saved; the page then offers its own origin.
	URL      string              `json:"url"`
	Clients  []ConnectorClient   `json:"clients"`
	Activity []ConnectorActivity `json:"activity"`
	// Mode is "sso" when a gateway signs Claude in; Recent then lists everyone it has signed Claude in for.
	Mode   string            `json:"mode,omitempty"`
	Recent []ConnectorRecent `json:"recent,omitempty"`
}

// MyClaudeResponse answers GET /api/me/claude: the caller's own connections.
// DELETE /api/me/claude/{id} ends one (204).
type MyClaudeResponse struct {
	// Mode is "sso" when a gateway signs Claude in; Archive then holds no connections.
	Mode    string            `json:"mode,omitempty"`
	Clients []ConnectorClient `json:"clients"`
	// SetUp is true when a Claude can be connected. URL is then the address it is
	// given, empty until a public address is saved, as in ConnectorResponse.
	SetUp bool   `json:"set_up,omitempty"`
	URL   string `json:"url,omitempty"`
	// Connection is the caller's own behind a gateway, absent until Claude has come.
	Connection *ConnectorRecent `json:"connection,omitempty"`
}

// ConnectorRecent is a person Claude has connected for: At is when it last
// came for them, Since when it first did.
type ConnectorRecent struct {
	User  Ref    `json:"user"`
	At    string `json:"at"`
	Since string `json:"since,omitempty"`
}

// LogEntry is one security-log line. Kind is signin, settings, users,
// upload_links, trash or claude. Subject is who or what was acted on, followed
// by what changed where the change is to what someone or something may reach,
// or to the rules that file documents; for a refused upload it is the reason.
// LastAt is set on a line that counts several refusals, to when the last was.
type LogEntry struct {
	At       string `json:"at"`
	Who      string `json:"who"`
	WhoID    int64  `json:"who_id,omitempty"` // absent where Who is no account
	What     string `json:"what"`
	Kind     string `json:"kind"`
	Where    string `json:"where"`
	Subject  string `json:"subject,omitempty"`
	ByClaude bool   `json:"by_claude,omitempty"`
	LastAt   string `json:"last_at,omitempty"`
}

// SecurityLogResponse answers GET /api/security-log?kind&cursor&limit (perm
// manage_settings), newest first.
type SecurityLogResponse struct {
	Entries    []LogEntry `json:"entries"`
	NextCursor string     `json:"next_cursor"`
}

// ProxySettings is the body of GET and PUT /api/settings/proxies (perm
// manage_settings; the PUT answer is the saved value). CIDRs are the peers
// trusted to state the client address (prefixes such as 192.0.2.0/24 or a
// single address), and Header names the header they send it in. Empty CIDRs
// means the remote address is used as is, and then Header is empty too.
// The answer also says how the caller appears: Peer is the address that
// connected, ClientIP what Archive takes the caller's address to be under this
// setting, and Forwarded the address headers present on the request. A PUT
// ignores these three.
type ProxySettings struct {
	CIDRs     []string          `json:"cidrs"`
	Header    string            `json:"header"`
	Peer      string            `json:"peer,omitempty"`
	ClientIP  string            `json:"client_ip,omitempty"`
	Forwarded map[string]string `json:"forwarded,omitempty"`
	// Version stands for CIDRs and Header as read: a PUT naming another is
	// refused. Without it the values are saved as sent.
	Version string `json:"version,omitempty"`
	// Warning says, in words for a person, that the setting does not fit this request.
	Warning string `json:"warning,omitempty"`
}

// MaintenanceStep is one step of a nightly maintenance run.
type MaintenanceStep struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	Error  string `json:"error,omitempty"`
}

// MaintenanceResponse answers GET /api/settings/maintenance (perm
// manage_settings): the last nightly run. Ran is false, and the rest empty,
// when none has happened yet.
type MaintenanceResponse struct {
	Ran   bool              `json:"ran"`
	At    string            `json:"at,omitempty"`
	OK    bool              `json:"ok"`
	Steps []MaintenanceStep `json:"steps"`
}

// HealthResponse answers GET /api/health (perm manage_settings): the state of
// each part for the settings overview.
type HealthResponse struct {
	Parts []HealthPart `json:"parts"`
	// Todo is what is left to set up, in the order to do it.
	Todo []Todo `json:"todo,omitempty"`
}

// Todo is one thing left to set up or see to. Link is the web route that does it, or a guide's address.
type Todo struct {
	Key  string `json:"key"`
	Text string `json:"text"`
	Link string `json:"link"`
}
