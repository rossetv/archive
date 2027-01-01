//go:build dev

package main

// The fake AI's answer follows the form it is sent: what it was not told of an
// attribute it reads from the paper's "Label: value" lines, and leaves empty
// where the paper has none.

import (
	"encoding/json"
	"strings"
	"time"
)

type formProperty struct {
	Type        string         `json:"type"`
	Description string         `json:"description"`
	Properties  map[string]any `json:"properties"`
}

// formOf is the properties of the form, as either provider is sent it.
func formOf(request []byte) map[string]formProperty {
	type format struct {
		Schema struct {
			Properties map[string]formProperty `json:"properties"`
		} `json:"schema"`
	}
	var body struct {
		Text struct {
			Format format `json:"format"`
		} `json:"text"`
		OutputConfig struct {
			Format format `json:"format"`
		} `json:"output_config"`
	}
	_ = json.Unmarshal(request, &body)
	if p := body.Text.Format.Schema.Properties; p != nil {
		return p
	}
	return body.OutputConfig.Format.Schema.Properties
}

// printedLines is the text of the document a request asks about, by line.
func printedLines(content []byte) (lines []string) {
	var turns []struct{ Content []struct{ Text string } }
	_ = json.Unmarshal(content, &turns)
	for _, turn := range turns {
		for _, part := range turn.Content {
			var doc struct {
				Pages []struct{ Text string }
			}
			if json.Unmarshal([]byte(part.Text), &doc) != nil {
				continue
			}
			for _, page := range doc.Pages {
				lines = append(lines, strings.Split(page.Text, "\n")...)
			}
		}
	}
	return lines
}

// The labels under which a paper prints a ready-made attribute; one of the
// household's own is printed under its name.
var printedAs = map[string][]string{
	"account": {"Account number", "Customer number"},
	"amount":  {"Amount due"},
	"due":     {"Please pay by"},
	"expires": {"Expires on"},
	"about":   {"About"},
	"number":  {"Invoice number"},
}

// fillForm adds to answer every property of the form it does not yet hold.
func fillForm(answer map[string]any, form map[string]formProperty, lines []string) {
	for property, p := range form {
		if _, ok := answer[property]; ok {
			continue
		}
		labels := printedAs[property]
		if labels == nil {
			name, _, _ := strings.Cut(p.Description, ": ")
			labels = []string{name}
		}
		var found []string
		for _, label := range labels {
			for _, line := range lines {
				if v, ok := strings.CutPrefix(strings.TrimSpace(line), label+": "); ok {
					found = append(found, v)
				}
			}
		}
		first := ""
		if len(found) > 0 {
			first = found[0]
		}
		switch {
		case p.Type == "boolean":
			answer[property] = false
		case p.Type == "array":
			names := []string{}
			if first != "" {
				names = strings.Split(first, ", ")
			}
			answer[property] = names
		case p.Properties["figure"] != nil:
			// The sign stays on the figure: filing reads the currency from it.
			answer[property] = map[string]string{"figure": first, "currency": ""}
		case p.Type == "object":
			id := map[string]any{"id": first, "others": []string{}}
			if len(found) > 1 {
				id["others"] = found[1:]
			}
			answer[property] = id
		default:
			if strings.Contains(p.Description, "YYYY-MM-DD") {
				if d, err := time.Parse("2 January 2006", first); err == nil {
					first = d.Format("2006-01-02")
				}
			}
			answer[property] = first
		}
	}
}
