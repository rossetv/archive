package fakes

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// The verdicts Amazon can write about a sender.
const (
	Pass    = "pass"
	Fail    = "fail"
	None    = "none"    // the sender's domain proves nothing either way
	NoBlock = "noblock" // the message as the sender wrote it, with nothing of Amazon's on top
)

// Verdict is what Amazon's block says. Helo, HeaderI and HeaderFrom are values the sender
// chooses; they go into the block unchanged and unchecked, and each has an honest default made
// from the envelope address's domain.
type Verdict struct {
	Result     string // Pass, Fail, None or NoBlock
	Helo       string // the server's name; "mail." and the domain
	HeaderI    string // header.i; "@" and the domain, and left out for None unless set
	HeaderFrom string // header.from; the domain
	Virus      string // the virus scan's word; PASS
}

// AmazonMail is message as Amazon SES saves it: its own block above what the sender wrote.
// from is the envelope address ("" for a bounce) and to the address Amazon says it was for,
// both also written unchanged.
func AmazonMail(from, to string, v Verdict, message []byte) []byte {
	if v.Result == NoBlock {
		return message
	}
	domain := from[strings.LastIndex(from, "@")+1:]
	if domain == "" {
		domain = "example.com"
	}
	helo, headerFrom, headerI := v.Helo, v.HeaderFrom, v.HeaderI
	if helo == "" {
		helo = "mail." + domain
	}
	if headerFrom == "" {
		headerFrom = domain
	}
	if headerI == "" && v.Result != None {
		headerI = "@" + domain
	}
	virus := v.Virus
	if virus == "" {
		virus = "PASS"
	}
	var spf string
	switch v.Result {
	case Pass:
		spf = "pass (spfCheck: domain of " + domain + " designates 192.0.2.1 as permitted sender)"
	case Fail:
		spf = "fail (spfCheck: domain of " + domain + " does not designate 192.0.2.1 as permitted sender)"
	case None:
		spf = "none (spfCheck: 192.0.2.1 is neither permitted nor denied by domain of " + domain + ")"
	default:
		panic(fmt.Sprintf("unknown verdict %q", v.Result))
	}
	spf += " client-ip=192.0.2.1; envelope-from=" + from + "; helo=" + helo + ";"
	dkim := "dkim=" + v.Result
	if headerI != "" {
		dkim += " header.i=" + headerI
	}
	id := fmt.Sprintf("%.20x", sha256.Sum256(message))

	block := []string{
		"Return-Path: <" + from + ">",
		"Received: from " + helo + " (mail.example.com [192.0.2.1])",
		" by inbound-smtp.eu-west-1.amazonaws.com with SMTP id " + id,
		" for " + to + ";",
		" Sat, 26 Dec 2026 12:00:00 +0000 (UTC)",
		"X-SES-Spam-Verdict: PASS",
		"X-SES-Virus-Verdict: " + virus,
		"Received-SPF: " + spf,
		"Authentication-Results: amazonses.com;",
		" spf=" + spf,
		" " + dkim + ";",
		" dmarc=" + v.Result + " header.from=" + headerFrom + ";",
		"X-SES-RECEIPT: bWFkZS11cCByZWNlaXB0",
		"X-SES-DKIM-SIGNATURE: a=rsa-sha256; q=dns/txt; b=bWFkZS11cA==; c=relaxed/simple; d=amazonses.com; v=1",
	}
	return append([]byte(strings.Join(block, "\r\n")+"\r\n"), message...)
}
