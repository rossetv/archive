//go:build dev

// Command standin runs one Archive full of made-up documents, with a fake AI,
// mailbox, Amazon S3, sending server and Cloudflare Access, for browser tests and for trying
// changes by hand. It reaches nothing outside this machine. Never ship it.
//
//	go build -tags dev,nodynamic,wasm2go -o standin ./internal/devtools/standin
//	./standin -data "$PWD/tmp-standin" -port 8181
//
// When it prints "ready", <data>/standin.json says how to sign in and where its
// control endpoint is; the log is <data>/standin.log. SIGTERM stops it.
//
//go:debug x509usefallbackroots=1
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/devtools/ruleai"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	team      = "standin.cloudflareaccess.com"
	audience  = "standin-aud"
	mailTo    = "docs@example.com"
	mailLogin = "bot"
)

// plain hides the TCP connection behind net.Conn, so files are copied out: the
// macOS sandbox breaks sendfile, which cuts the answer after 512 bytes.
type plain struct{ net.Listener }

func (p plain) Accept() (net.Conn, error) {
	c, err := p.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return struct{ net.Conn }{c}, nil
}

// stderr stays the terminal once the log goes to a file.
var stderr = os.Stderr

func must(err error) {
	if err != nil {
		log.Print(err)
		if os.Stderr != stderr {
			_, _ = fmt.Fprintln(stderr, "standin:", err)
		}
		os.Exit(1)
	}
}

type options struct {
	data, mode, ai  string
	port, docs, ctl int
	tls, empty      bool
	pages, american bool
	attributes      string
	model           string
	rules           string
	board, desk     bool
	household, few  bool
	locked, noPiles bool
	guess           bool
	copies, keeps   bool
	many            int
	trash           int
}

func main() {
	var o options
	flag.StringVar(&o.data, "data", "", "data folder, absolute (required)")
	flag.IntVar(&o.port, "port", 8181, "http port; https is served on port+1")
	flag.StringVar(&o.mode, "mode", "direct", "direct or access")
	flag.BoolVar(&o.tls, "tls", false, "public address is https://localhost:port+1")
	flag.IntVar(&o.docs, "docs", 120, "documents added on top of the 36 of the dev seed")
	flag.BoolVar(&o.empty, "empty", false, "seed nothing; standin.json gets the one-time setup link")
	flag.BoolVar(&o.pages, "pages", false, "add long, mixed and tall documents, named in standin.json")
	flag.StringVar(&o.attributes, "attributes", "", "add the household with attributes: settings (Account, Team and Club on) or library (every ready-made one on)")
	flag.BoolVar(&o.american, "american", false, "add a few documents with American spellings")
	flag.StringVar(&o.model, "model", "gpt-5-mini", "OpenAI model that files documents; one with a known price, such as gpt-6-luna, shows costs")
	flag.StringVar(&o.rules, "rules", "", "add numbered rules, two collection rules and an attribute, checked: change, merge or ask (how the clash about amounts is settled), same (two near-duplicates), three (three rules in one clash) or cantwork (a clash and a rule that can't work)")
	flag.BoolVar(&o.board, "board", false, "make the household that Settings is looked at with, instead of the usual one: Alex, Sam, Robin and someone invited, collections, groups, instructions, emails and what Claude did")
	flag.BoolVar(&o.desk, "desk", false, "make the household that Activity is looked at with: that of -board, with eight papers that wait for an answer (two of several pages), three held emails and changes of the last few days")
	flag.BoolVar(&o.copies, "copies", false, "like -desk, with papers that are each here twice and wait to be asked about, one of them already filed twice")
	flag.BoolVar(&o.keeps, "keeps", false, "like -copies, but the AI is certain that the two window scans are one paper, so Archive keeps the better one itself")
	flag.BoolVar(&o.household, "household", false, "make the household the Library is looked at with, instead of the usual one: 148 papers in five folders, three of them with a question")
	flag.BoolVar(&o.locked, "locked", false, "with -household, add 24 payslips that open with "+heron+" and 2 bank statements that open with "+tide+", all waiting for their password")
	flag.BoolVar(&o.few, "few", false, "like -household with twenty papers, two folders and two piles")
	flag.BoolVar(&o.noPiles, "no-piles", false, "with -few, no three papers alike")
	flag.BoolVar(&o.guess, "guess", false, "leave every detail on its best guess, instead of the settings the households are made with")
	flag.IntVar(&o.many, "many", 0, "like -household with this many papers, written straight into the database")
	flag.IntVar(&o.trash, "trash", 0, "with -household or -many, this many papers in the Trash; -household -trash 11 are those the Trash page is designed with")
	flag.IntVar(&o.ctl, "control", 0, "control endpoint port (0 picks a free one)")
	flag.StringVar(&o.ai, "ai", "ok", "fake AI mode after seeding; not ok leaves one document processing or failing")
	flag.Parse()
	if o.data == "" {
		log.Fatal("-data is required")
	}
	if o.attributes != "" && o.attributes != settingsSet && o.attributes != librarySet {
		log.Fatalf("-attributes takes %s or %s", settingsSet, librarySet)
	}
	if o.rules != "" && !slices.Contains(ruleSets, o.rules) {
		log.Fatalf("-rules takes %s", strings.Join(ruleSets, ", "))
	}
	if o.rules != "" && o.attributes != "" {
		log.Fatal("-rules and -attributes do not go together")
	}
	o.copies = o.copies || o.keeps
	o.desk = o.desk || o.copies
	o.board = o.board || o.desk
	if o.board && (o.empty || o.attributes != "" || o.rules != "" || o.madeHome()) {
		log.Fatal("-board and -desk do not go with -empty, -attributes, -rules, -household, -few or -many")
	}
	if err := cmp.Or(o.homeFlags(), o.trashFlags()); err != nil {
		log.Fatal(err)
	}
	sandbox()
	run(o)
}

// listen takes the http port and, with useTLS, the one above it, now, before the
// fakes can be given that one.
func listen(port int, useTLS bool) (ln, tlsLn net.Listener) {
	for tries := 0; ; tries++ {
		ln, err := loopback(port)
		if err == nil && useTLS {
			if tlsLn, err = loopback(ln.Addr().(*net.TCPAddr).Port + 1); err != nil {
				_ = ln.Close()
			}
		}
		if err == nil {
			return ln, tlsLn
		}
		// A free port does not say the next one is free too: draw another.
		if port != 0 || tries == 20 {
			must(err)
		}
	}
}

// loopback takes port on 127.0.0.1, unless another program has it on ::1, as one that
// listens on every address does. Browsers try localhost there first, and would wait for that program.
func loopback(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	other := fmt.Sprintf("[::1]:%d", ln.Addr().(*net.TCPAddr).Port)
	if c, err := net.DialTimeout("tcp", other, time.Second); err == nil {
		_ = c.Close()
		_ = ln.Close()
		return nil, fmt.Errorf("another program listens on %s", other)
	}
	return ln, nil
}

func run(o options) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	began := time.Now()

	must(os.MkdirAll(o.data, 0o700))
	infoPath := filepath.Join(o.data, "standin.json")
	_ = os.Remove(infoPath) // a waiter must not read the last start's
	logFile, err := os.Create(filepath.Join(o.data, "standin.log"))
	must(err)
	os.Stderr = logFile
	log.SetOutput(logFile)

	ln, tlsLn := listen(o.port, o.tls)
	o.port = ln.Addr().(*net.TCPAddr).Port
	public := fmt.Sprintf("http://localhost:%d", o.port)
	if o.tls {
		public = fmt.Sprintf("https://localhost:%d", o.port+1)
	}

	fake.keeps = o.keeps
	if offer := ruleai.Offer(o.rules); offer == ruleai.Merge || offer == ruleai.Ask {
		fake.setOffer(offer)
	}
	var papers []homePaper
	if o.board {
		addBoardPapers()
	}
	if o.desk {
		renameForDesk()
	}
	if o.household || o.few {
		papers = homePapers(o, time.Now())
		addHomePapers(papers)
	}
	if o.locked {
		addLockedAnswers()
	}
	sign := wallOff()
	creds := loadCredentials(o.data)
	var aiDelay time.Duration
	if o.ai == "slow" {
		aiDelay = 10 * time.Minute
	}
	left := o.ai != "ok" && creds.AI == o.ai
	if left { // from the start, or the document left behind would be filed
		fake.set(o.ai, aiDelay)
	}
	aiSrv := httptest.NewServer(http.HandlerFunc(fakeAI))
	ms := mailbox(creds.Mail)
	// One client for every job: the app makes a transport per AI client, whose idle
	// connections to a local server never close and use up the machine's ports.
	aiClient := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 5 * time.Minute, MaxIdleConnsPerHost: 8}}
	cfg := app.Config{Data: o.data, Addr: ln.Addr().String(), AIOptions: []ai.Option{ai.WithBaseURL(aiSrv.URL), ai.WithHTTPClient(aiClient)}}
	a, err := app.New(ctx, cfg)
	must(err)
	done := make(chan error, 1)

	samples := filepath.Join(o.data, "samples")
	again := creds.Made != 0
	lib := &library{a: a, creds: creds, public: public, render: renderer{eng: a.PDF, dir: o.data}, guess: o.guess}
	var users int
	must(a.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users))
	fresh := users == 0 && !o.empty
	if fresh {
		lib.unsureAs(ctx, `UPDATE attributes SET unsure = iif(builtin IN ('sender', 'type', 'person', 'account'), 'ask', 'leave')`)
	}
	if o.desk && !fresh { // a paper tried again after a restart
		addDeskPapers()
		if o.copies {
			addCopyPapers()
		}
	}
	switch {
	case fresh && o.board:
		lib.boardPeople(ctx)
	case fresh && o.madeHome():
		lib.homeUsers(ctx, o.few)
	case fresh:
		lib.seed(ctx, cfg)
	}
	ids := lib.userIDs(ctx)
	seeded := !o.empty && ids["alex"] != 0
	if seeded {
		// The fake servers live on fresh ports each start, so re-point them.
		ch := settings.AIChoice{Provider: "openai", Model: "gpt-5-mini"}
		must(a.Settings.Put(ctx, settings.KeyPublicURL, public))
		// Saved again, a key that works would read as never tried.
		if key, err := a.Secrets.Use(ctx, secrets.OpenAIKey, secrets.OpenAIHost); err != nil || key != creds.AIKey {
			must(a.Secrets.Set(ctx, secrets.OpenAIKey, secrets.OpenAIHost, creds.AIKey))
		}
		filing := settings.AIChoice{Provider: "openai", Model: o.model}
		if !slices.ContainsFunc(openAIModels, func(m [2]string) bool { return m[0] == o.model }) {
			openAIModels = append(openAIModels, [2]string{o.model})
		}
		steps := settings.AI{OCR: ch, Classify: filing, Embed: settings.AIChoice{Provider: "openai", Model: "text-embedding-3-small"}}
		// Saved again, the same choice would still have the attributes' form tried anew.
		if saved, err := a.Settings.AI(ctx); err != nil || saved != steps {
			must(a.Settings.Put(ctx, settings.KeyAI, steps))
		}
	}
	lib.resume(ctx, ms)
	go func() { done <- a.Run(ctx) }()
	if fresh {
		if o.board {
			lib.boardFiles(ctx, o.docs, ids, cfg.AIOptions)
		} else if o.madeHome() {
			lib.homeFiles(ctx, o, papers, ids["alex"], cfg.AIOptions)
			lib.throwAway(ctx, o, ids)
		} else if o.attributes != "" {
			lib.household(ctx, o.attributes, o.docs, ids["alex"], cfg.AIOptions)
		} else {
			lib.fill(ctx, o.docs, ids["alex"])
		}
		if o.rules != "" {
			lib.rules(ctx, o.rules, ids["alex"], cfg.AIOptions)
		}
		if o.pages {
			lib.addPageSamples(ctx, ids["alex"])
		}
		if o.american {
			lib.addAmerican(ctx, ids["alex"])
		}
	}
	duplicate := pagesPDF(makePaper(1, 1).Pages, nil, "")
	if seeded {
		duplicate = pagesPDF(makePaper(tenancy, 12).Pages, nil, "")
	}
	if !again {
		drawSamples(ctx, lib.render, samples)
	}
	must(os.WriteFile(filepath.Join(samples, "duplicate-of-seeded.pdf"), duplicate, 0o600))
	bigPDF(filepath.Join(samples, bigSample))
	writeStamped(samples)
	if o.desk {
		lib.writeDeskScan(ctx, samples)
	}

	ctl := &control{a: a, mail: ms, r: lib.render, public: public, totp: creds.TOTP}
	if seeded {
		if m, err := a.Settings.SavedMail(ctx); err != nil || m.Host == "" {
			// Strangers' mail would add to the count beside Activity, and the desk has its own.
			lib.pointMail(ctx, ms, ctl, ids["alex"], fresh && !o.madeHome() && !o.desk)
		} else if err := a.Mail.Poll(ctx); err != nil {
			log.Print("first mail poll: ", err)
		}
	}

	if fresh && o.board {
		lib.boardLife(ctx, ms, ctl, ids, cfg.AIOptions)
		if o.desk {
			lib.deskLife(ctx, ms, ctl, ids)
		}
		if o.copies {
			lib.copyLife(ctx, ids)
		}
	}

	// Sign-in mode last: in access mode the seeding cookie would stop working.
	si := settings.SignIn{Mode: settings.ModeDirect, Passkeys: true, PasswordCode: true, SessionDays: 30}
	if o.mode == "access" {
		si.Mode, si.CFTeamDomain, si.WebAudience, si.MCPAudience = settings.ModeCloudflare, team, audience, audience+"-mcp"
	}
	if seeded {
		must(a.Settings.Put(ctx, settings.KeySignIn, si))
	}

	info := map[string]any{"url": public, "mode": o.mode, "password": creds.Password, "imap": ms.addr, "ai": aiSrv.URL, "samples": samples}
	for who, id := range ids {
		email := who + "@example.com"
		info[who] = map[string]string{"email": email, "password": creds.Password, "totp_secret": creds.TOTP[who], "session": lib.session(ctx, who, id), "access_jwt": sign(email)}
	}
	if o.pages && seeded {
		info["page_samples"] = lib.pageSampleIDs(ctx)
	}
	info["mail"] = map[string]any{"server": "127.0.0.1", "port": ms.port, "security": "none", "login": mailLogin, "password": creds.Mail, "accept_for": mailTo}
	info["ses"] = map[string]any{"region": sesRegion, "bucket": sesBucket, "folder": "inbox/", "access_key_id": sesKeyID, "secret_key": sesSecret, "accept_for": sesTo}
	info["smtp"] = map[string]any{"server": smtpHost, "port": 465, "security": "tls", "login": smtpFrom, "password": smtpPass, "from": smtpFrom}
	info["control"] = ctl.serve(o.ctl)
	if o.empty {
		if !ctl.works(ctx, auth.LinkSetup, creds.Links[auth.LinkSetup]) {
			tok, _, err := a.Auth.EnsureSetupLink(ctx)
			must(err)
			creds.Links[auth.LinkSetup] = tok
		}
		if tok := creds.Links[auth.LinkSetup]; tok != "" { // none once somebody has signed up
			info["setup_link"] = public + "/#/setup/" + tok
		}
	} else if seeded && !o.board { // a link to an invitation would stand among the people
		info["links"] = ctl.links(ctx, ids, creds.Links)
	}

	handler := guardMail(a.Handler, a.Settings.Mail)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(plain{ln}) }()
	if o.tls {
		tl := httptest.NewUnstartedServer(handler)
		_ = tl.Listener.Close()
		tl.Listener = plain{tlsLn}
		tl.StartTLS()
		defer tl.Close()
	}
	if o.ai != "ok" && seeded && !left {
		fake.set(o.ai, aiDelay)
		msg, _, err := ctl.message(ctx, mailRequest{Subject: "Just arrived"})
		must(err)
		ms.append(inbox, msg)
		creds.Arrived = append(creds.Arrived, msg)
		a.Mail.Trigger()
		time.Sleep(3 * time.Second)
	}
	info["documents"] = lib.counts(ctx)
	creds.Made, creds.AI, creds.Health = time.Now().Unix(), o.ai, a.Health.Snapshot()
	creds.save(o.data)
	info["seed_seconds"] = time.Since(began).Seconds()
	j, err := json.MarshalIndent(info, "", "  ")
	must(err)
	writeWhole(infoPath, j)
	log.Printf("ready %s documents=%v", public, info["documents"])
	fmt.Printf("ready %s\n", public)
	<-ctx.Done()
	_ = srv.Close()
	<-done
	_ = a.Close()
	_ = os.Remove(filepath.Join(samples, bigSample)) // a copy of the folder would carry it whole
}
