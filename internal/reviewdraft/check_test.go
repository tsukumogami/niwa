package reviewdraft

import (
	"reflect"
	"testing"
)

func linkAt(where string, line int, kind, host string) CheckLink {
	return CheckLink{CheckPlace: CheckPlace{Where: where, Line: line}, Kind: kind, Host: host}
}

func TestCheckTextLinks(t *testing.T) {
	body := "see [docs](https://Docs.Example.com/a?b=c) and ![x](http://img.example.net:8080/p.png)\n" +
		"<img src=\"//tracker.example.org/i.gif\"> <a href='https://b\u00fccher.example/x'>y</a>\n" +
		"bare https://raw.example.io/x, www.plain.example and [rel](../README.md)\n" +
		"[ref]: https://defined.example/x\n" +
		"[mail](mailto:a@b.c) ![d](data:image/png;base64,AAAA) [empty]()"
	got := CheckText(body, nil).Links
	want := []CheckLink{
		linkAt("body", 1, LinkKindLink, "docs.example.com"),
		linkAt("body", 1, LinkKindImage, "img.example.net"),
		linkAt("body", 2, LinkKindImage, "tracker.example.org"),
		linkAt("body", 2, LinkKindLink, "xn--bcher-kva.example"),
		linkAt("body", 3, LinkKindLink, "github.com"),
		linkAt("body", 3, LinkKindLink, "raw.example.io"),
		linkAt("body", 3, LinkKindLink, "www.plain.example"),
		linkAt("body", 4, LinkKindLink, "defined.example"),
		linkAt("body", 5, LinkKindLink, "mailto:"),
		linkAt("body", 5, LinkKindImage, "data:"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("links:\n got %+v\nwant %+v", got, want)
	}
}

// TestCheckTextLinksABrowserReadsOffSite covers destinations that look
// relative or truncated but that a browser follows to another host.
func TestCheckTextLinksABrowserReadsOffSite(t *testing.T) {
	body := "[a](/\\evil.example/x) [b](\\\\evil2.example) [c](https:/\\evil3.example)\n" +
		"<a href=\"https://ev\til4.example/x\">t</a> [![i](https://img.example/p.png)](https://outer.example/)\n" +
		"[d](<https://angle.example/a b>) [e](http:evil5.example)"
	got := CheckText(body, nil).Links
	want := []CheckLink{
		linkAt("body", 1, LinkKindLink, "evil.example"),
		linkAt("body", 1, LinkKindLink, "evil2.example"),
		linkAt("body", 1, LinkKindLink, "evil3.example"),
		linkAt("body", 2, LinkKindImage, "img.example"),
		linkAt("body", 2, LinkKindLink, "outer.example"),
		linkAt("body", 2, LinkKindLink, "evil4.example"),
		linkAt("body", 3, LinkKindLink, "angle.example"),
		linkAt("body", 3, LinkKindLink, "evil5.example"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("links:\n got %+v\nwant %+v", got, want)
	}
}

// TestCheckTextLinksAutolinks: a link in angle brackets needs no "//" and may
// lead to the host it names, so each form is listed with that host, and one
// that another pattern already finds is still listed once.
func TestCheckTextLinksAutolinks(t *testing.T) {
	for link, host := range map[string]string{
		"<https:evil.example>":            "evil.example",
		"<https:/evil.example>":           "evil.example",
		"<HTTPS:evil.example/a?b#c>":      "evil.example",
		"<http:&#101;vil.example>":        "evil.example",
		"<https://evil.example>":          "evil.example",
		"[a](<https:evil.example>)":       "evil.example",
		"<a href=\"https:evil.example\">": "evil.example",
		"<mailto:a@b.example>":            "mailto:",
	} {
		got := CheckText("see "+link+" here", nil).Links
		want := []CheckLink{linkAt("body", 1, LinkKindLink, host)}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: links = %+v, want %+v", link, got, want)
		}
	}
	if got := CheckText("a < b: c > d and <b>x</b> and <not a link: x>", nil).Links; len(got) != 0 {
		t.Errorf("text with no link lists %+v", got)
	}
}

// TestCheckTextLinksNothingHides covers destinations whose markup would
// otherwise hide or misplace the host: an unclosed angle bracket, character
// references, backslash escapes, a srcset of several URLs, and link
// definitions inside a block quote or list item.
func TestCheckTextLinksNothingHides(t *testing.T) {
	body := "[a](<https://unclosed.example/x) [b](&#104;ttps://entity.example) [c](https\\://escaped.example)\n" +
		"<img srcset=\"https://one.example/a.png 1x, https://two.example/b.png 2x\">\n" +
		"> [q]: //quoted.example/x\n" +
		"- [l]: https://listed.example/x\n" +
		"[e]: https\\://escaped-def.example"
	c := CheckText(body, nil)
	want := []CheckLink{
		linkAt("body", 1, LinkKindLink, "unclosed.example"),
		linkAt("body", 1, LinkKindLink, "entity.example"),
		linkAt("body", 1, LinkKindLink, "escaped.example"),
		linkAt("body", 2, LinkKindImage, "one.example"),
		linkAt("body", 2, LinkKindImage, "two.example"),
		linkAt("body", 3, LinkKindLink, "quoted.example"),
		linkAt("body", 4, LinkKindLink, "listed.example"),
		linkAt("body", 5, LinkKindLink, "escaped-def.example"),
	}
	if !reflect.DeepEqual(c.Links, want) {
		t.Fatalf("links:\n got %+v\nwant %+v", c.Links, want)
	}
	defs := 0
	for _, h := range c.Hidden {
		if h.Kind == HiddenLinkDefinition {
			defs++
		}
	}
	if defs != 3 {
		t.Errorf("hidden = %+v, want both link definitions", c.Hidden)
	}
}

func TestCheckTextHiddenMarkup(t *testing.T) {
	c := CheckText("<!DOCTYPE html>\nok\n<![CDATA[x]]>\n<?php x ?>", nil)
	want := []CheckHidden{
		{CheckPlace: CheckPlace{Where: "body", Line: 1}, Kind: HiddenHTMLComment},
		{CheckPlace: CheckPlace{Where: "body", Line: 3}, Kind: HiddenHTMLComment},
		{CheckPlace: CheckPlace{Where: "body", Line: 4}, Kind: HiddenHTMLComment},
	}
	if !reflect.DeepEqual(c.Hidden, want) {
		t.Fatalf("hidden = %+v, want %+v", c.Hidden, want)
	}
}

func TestCheckTextSuggestionFences(t *testing.T) {
	body := "````suggestion\nx\n````\n- item\n  ```suggestion\n  y\n  ```\n> ~~~~ Suggestion\n```go\n```\n1. ```suggestion\n- ```suggestion"
	got := CheckText(body, nil).Suggestions
	want := []CheckPlace{{Where: "body", Line: 1}, {Where: "body", Line: 5}, {Where: "body", Line: 8}, {Where: "body", Line: 11}, {Where: "body", Line: 12}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("suggestions = %+v, want %+v", got, want)
	}
}

func TestCheckTextNamesAndBlocks(t *testing.T) {
	body := "Thanks @alice and @acme/reviewers, not a@b.example.\n" +
		"Fixes #12, GH-13 and acme/widget#14.\n" +
		"<!-- hidden note -->\n" +
		"<details><summary>more</summary>\n" +
		"[label]: https://x.example\n" +
		"/lgtm\n" +
		"  /approve now\n" +
		"/usr/bin is a path"
	comments := []Comment{{Path: "a.go", Line: 3, Side: SideRight, Body: "```suggestion\nfixed()\n```"}}
	c := CheckText(body, comments)
	place := func(where string, line int) CheckPlace { return CheckPlace{Where: where, Line: line} }
	wantMentions := []CheckName{
		{CheckPlace: place("body", 1), Name: "@alice"},
		{CheckPlace: place("body", 1), Name: "@acme/reviewers", Team: true},
	}
	if !reflect.DeepEqual(c.Mentions, wantMentions) {
		t.Errorf("mentions = %+v", c.Mentions)
	}
	wantRefs := []CheckName{
		{CheckPlace: place("body", 2), Name: "acme/widget#14"},
		{CheckPlace: place("body", 2), Name: "#12"},
		{CheckPlace: place("body", 2), Name: "GH-13"},
	}
	if !reflect.DeepEqual(c.References, wantRefs) {
		t.Errorf("references = %+v", c.References)
	}
	wantHidden := []CheckHidden{
		{CheckPlace: place("body", 3), Kind: HiddenHTMLComment},
		{CheckPlace: place("body", 4), Kind: HiddenDetails},
		{CheckPlace: place("body", 5), Kind: HiddenLinkDefinition},
	}
	if !reflect.DeepEqual(c.Hidden, wantHidden) {
		t.Errorf("hidden = %+v", c.Hidden)
	}
	wantSlash := []CheckName{
		{CheckPlace: place("body", 6), Name: "/lgtm"},
		{CheckPlace: place("body", 7), Name: "/approve"},
	}
	if !reflect.DeepEqual(c.SlashCommands, wantSlash) {
		t.Errorf("slash commands = %+v", c.SlashCommands)
	}
	if want := []CheckPlace{place("comments[0]", 1)}; !reflect.DeepEqual(c.Suggestions, want) {
		t.Errorf("suggestions = %+v", c.Suggestions)
	}
	if c.ConfirmEntropy || len(c.HighEntropy) != 0 {
		t.Errorf("high entropy = %+v", c.HighEntropy)
	}
}

// TestCheckTextHighEntropy: a token-like run and a full commit id are listed
// with their place and length and ask for confirmation; long words, a single
// repeated class and short runs aren't.
func TestCheckTextHighEntropy(t *testing.T) {
	body := "token: ab12CD34ef56GH78ij90KL12mn34OP56qr78\n" +
		"commit 0123456789abcdef0123456789abcdef01234567 here\n" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa some_long_snake_case_identifier_name_here 0123456789abcdef"
	c := CheckText(body, nil)
	want := []CheckEntropy{
		{CheckPlace: CheckPlace{Where: "body", Line: 1}, Column: 8, Length: 36},
		{CheckPlace: CheckPlace{Where: "body", Line: 2}, Column: 8, Length: 40},
	}
	if !reflect.DeepEqual(c.HighEntropy, want) || !c.ConfirmEntropy {
		t.Fatalf("high entropy = %+v, confirm %v", c.HighEntropy, c.ConfirmEntropy)
	}
}

func TestCheckTextEmpty(t *testing.T) {
	c := CheckText("Looks good.", []Comment{{Path: "a.go", Line: 1, Side: SideRight, Body: "Nice."}})
	if !c.Empty() || c.Links == nil || c.HighEntropy == nil {
		t.Fatalf("check = %+v, want empty lists, not nil", c)
	}
}
