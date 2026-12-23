//go:build dev

package main

import (
	"strings"
	"testing"
)

func TestMailFromANameAndAddressSaysTheAddressDomain(t *testing.T) {
	raw, _, err := (&control{}).message(t.Context(), mailRequest{From: "Alex Doe <alex@example.net>"})
	if err != nil {
		t.Fatal(err)
	}
	if head, _, _ := strings.Cut(string(raw), "\r\n"); !strings.HasSuffix(head, "header.from=example.net") {
		t.Errorf("first line = %q", head)
	}
}
