// Package health keeps the last known state of each part of the system, for
// the health pill and warnings in the app. State lives in memory only.
package health

import (
	"sort"
	"sync"
	"time"
)

// Parts that report health.
const (
	Mail        = "mail"
	AIAnthropic = "ai_anthropic"
	AIOpenAI    = "ai_openai"
	Connector   = "connector"
	SignIn      = "signin"
	// Attributes fails while the AI provider refuses the form that asks for the
	// household's attributes.
	Attributes = "attributes"
	// Confirmations fails while the emails about filed mail cannot be sent.
	Confirmations = "confirmations"
)

// Status is the last report of one part. Message is a short fixed sentence,
// safe to show anywhere; Detail is the raw error and belongs on the part's own
// settings page for admins only.
type Status struct {
	Part    string `json:"part"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
	// Fault names a failure whose fix is not "try again", so the client need not read Message.
	Fault string    `json:"fault,omitempty"`
	At    time.Time `json:"at"`
}

var failMessages = map[string]string{
	Mail:          "Email can't connect",
	AIAnthropic:   "The Anthropic key or service isn't working",
	AIOpenAI:      "The OpenAI key or service isn't working",
	Connector:     "The Claude connector isn't working",
	SignIn:        "Sign-in needs attention",
	Attributes:    "The AI provider refused your attributes",
	Confirmations: "Confirmation emails can't be sent",
}

// FaultPassword marks a mailbox that needs its password entered.
const FaultPassword = "needs_password"

// FaultProxy marks a mailbox that the outgoing proxy stands in the way of.
const FaultProxy = "proxy"

// FaultAmazon marks a failing Amazon SES inbox.
const FaultAmazon = "amazon"

// The faults of an AI provider whose fix is known: an account out of credit, a
// refused key, and a model that will not take the request.
const (
	FaultBilling = "billing"
	FaultKey     = "key"
	FaultModel   = "model"
)

// Message returns the fixed sentence for a failing part.
func Message(part string) string {
	if m, ok := failMessages[part]; ok {
		return m
	}
	return "Something needs attention"
}

var explanations = map[string]string{
	Mail:        "The mailbox refused the login or can't be reached. Nothing is lost; mail will be read once it connects.",
	AIAnthropic: "Nothing is lost; documents waiting for Anthropic are tried again.",
	AIOpenAI:    "Nothing is lost; documents waiting for OpenAI are tried again.",
	Connector:   "Claude could not use the connection. Nothing is lost; ask the person to connect Claude again.",
	SignIn:      "Something about signing in is not working. People already signed in are not affected.",
	Attributes: "Documents are still filed, with the added ones filled in one by one. " +
		"Turn off or change the one you added last.",
	Confirmations: "Your documents are filed all the same.",
}

var faultExplanations = map[string]string{
	FaultBilling: "Documents wait, and start again once the account can pay and Test is pressed.",
	FaultKey:     "Documents wait, and start again once a new key is saved.",
	FaultModel:   "Documents wait, and start again once another model is saved.",
}

const proxyExplanation = "Nothing is lost; mail will be read once it gets past the proxy."

const amazonExplanation = "Archive can't collect mail from the bucket. Amazon keeps it for 30 days, and Archive reads it once this is put right."

// Explanation returns the second fixed sentence for a failing part: what it
// means and what happens meanwhile. fault is the part's Status.Fault.
func Explanation(part, fault string) string {
	if m, ok := faultExplanations[fault]; ok && (part == AIAnthropic || part == AIOpenAI) {
		return m
	}
	if part == Mail && fault == FaultProxy {
		return proxyExplanation
	}
	if part == Mail && fault == FaultAmazon {
		return amazonExplanation
	}
	if m, ok := explanations[part]; ok {
		return m
	}
	return "Open its tile in Settings to see what is wrong."
}

// Registry is safe for concurrent use.
type Registry struct {
	mu    sync.Mutex
	state map[string]Status
	// refused holds, by part, the documents refused since a call last worked.
	refused map[string]map[int64]bool
	now     func() time.Time
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{state: map[string]Status{}, refused: map[string]map[int64]bool{}, now: time.Now}
}

// Refused records that part refused a document and says how many different ones
// it has refused since a call last worked.
func (r *Registry) Refused(part string, document int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refused[part] == nil {
		r.refused[part] = map[int64]bool{}
	}
	r.refused[part][document] = true
	return len(r.refused[part])
}

// Proved records that a call to part worked, which ends a run of refusals.
func (r *Registry) Proved(part string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.refused, part)
}

// Set records the state of a part. detail is kept for the part's own page; the
// message everyone sees is the fixed sentence for the part.
func (r *Registry) Set(part string, ok bool, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Part: part, OK: ok, At: r.now()}
	if ok {
		delete(r.refused, part)
	} else {
		st.Message, st.Detail = Message(part), detail
	}
	r.state[part] = st
}

// Forget drops what was reported about a part, which is then unknown again.
func (r *Registry) Forget(part string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.state, part)
	delete(r.refused, part)
}

// SetFailed records a failing part with its own sentence instead of the part's
// fixed one, for a fault whose fix differs from the usual; fault names it.
func (r *Registry) SetFailed(part, fault, message, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state[part] = Status{Part: part, Fault: fault, Message: message, Detail: detail, At: r.now()}
}

// Snapshot returns every reported part, sorted by name.
func (r *Registry) Snapshot() []Status {
	r.mu.Lock()
	out := make([]Status, 0, len(r.state))
	for _, s := range r.state {
		out = append(out, s)
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Part < out[j].Part })
	return out
}

// Warnings returns the parts that are not OK.
func (r *Registry) Warnings() []Status {
	out := []Status{}
	for _, s := range r.Snapshot() {
		if !s.OK {
			out = append(out, s)
		}
	}
	return out
}
