package mcp

import (
	"strings"
	"testing"
)

// A password typed to Claude would stay in the chat.
func TestLockedFilesAreOpenedInArchiveNotInTheChat(t *testing.T) {
	for _, want := range []string{
		"types its password in Archive, at the document's url",
		"Never ask for the password or take it in the chat",
		"looks_right files it as it is, still locked and without its text",
	} {
		if !strings.Contains(instructions, want) {
			t.Errorf("the instructions lack %q", want)
		}
	}
	if strings.Contains(instructions, "copy without the password") {
		t.Error("the instructions still ask for a copy without the password")
	}
}
