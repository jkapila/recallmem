package memory

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

func fact(k, v string) Item { return Item{Kind: "fact", Key: k, Value: v} }

func TestSupersedeWritesWas(t *testing.T) {
	doc, _ := Merge("", []Item{{Kind: "decision", Key: "Early bird price", Value: "₹1,499", Tags: []string{"pricing"}}}, "2026-01-01")
	out, res := Merge(doc, []Item{{Kind: "decision", Key: "early-bird_price", Value: "₹1,999"}}, "2026-02-01")
	if len(res.Replaced) != 1 || res.Replaced[0].Old != "₹1,499" {
		t.Fatalf("result %+v", res)
	}
	want := "- [decision] Early bird price: ₹1,999 #pricing (since 2026-02-01)\n  - was: ₹1,499 (2026-01-01 to 2026-02-01)\n"
	if !strings.Contains(out, want) {
		t.Fatalf("missing %q in\n%s", want, out)
	}
	if !strings.Contains(out, "## Decisions\n"+want) {
		t.Fatal("decision not under ## Decisions")
	}
}

func TestSameValueKeepsFirstSeen(t *testing.T) {
	doc, _ := Merge("", []Item{{Kind: "fact", Key: "k", Value: "v", Tags: []string{"a"}}}, "2026-01-01")
	out, res := Merge(doc, []Item{{Kind: "fact", Key: "K", Value: "v", Tags: []string{"b"}}}, "2026-03-01")
	if len(res.Unchanged) != 1 || !strings.Contains(out, "- [fact] k: v #a #b (since 2026-01-01)") {
		t.Fatalf("%+v\n%s", res, out)
	}
	if out2, _ := Merge(out, []Item{fact("k", "v")}, "2026-04-01"); out2 != out {
		t.Fatal("no-op changed the text")
	}
}

func TestOlderDateIgnored(t *testing.T) {
	doc, _ := Merge("", []Item{fact("k", "new")}, "2026-05-01")
	out, res := Merge(doc, []Item{fact("k", "old")}, "2026-04-01")
	if out != doc || len(res.Ignored) != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestNoKeyDedup(t *testing.T) {
	doc, _ := Merge("", []Item{{Kind: "fact", Value: "uses sqlite"}}, "2026-01-01")
	out, res := Merge(doc, []Item{{Kind: "fact", Value: "uses sqlite"}, {Kind: "fact", Value: "uses go"}}, "2026-01-02")
	if len(res.Unchanged) != 1 || len(res.Added) != 1 || strings.Count(out, "uses sqlite") != 1 {
		t.Fatalf("%+v\n%s", res, out)
	}
}

func TestHandoffReplaces(t *testing.T) {
	doc, _ := Merge("", []Item{{Kind: "handoff", Value: "Resume with: a"}}, "2026-01-01")
	out, _ := Merge(doc, []Item{{Kind: "handoff", Value: "Resume with: b"}}, "2026-01-02")
	if strings.Count(out, "[handoff]") != 1 || !strings.Contains(out, "Resume with: b") || strings.Contains(out, "was:") {
		t.Fatal(out)
	}
}

const handFile = `---
title: Demo
type: recallmem-memory
project: demo
aliases: [x]
owner: me
---

# My notes

## Facts
- [ ] buy milk
- [x] done thing
- [-] dropped
- [fact] base url: http://x
  - was: http://y (2026-01-01 to 2026-01-02)
- see [text](http://z) and [[Target]] at [00:00:11]
- [idea] unknown category
- [fact]
- [fact] ` + "toolong " + `

## Decisions

## Handoff
`

func TestHandEditedRoundTrip(t *testing.T) {
	out, res := Merge(handFile, []Item{fact("port", "8080")}, "2026-02-01")
	if len(res.Added) != 1 {
		t.Fatal(res)
	}
	added := "- [fact] port: 8080 (since 2026-02-01)"
	// The new line goes after the last item of ## Facts.
	if strings.Replace(out, added+"\n", "", 1) != handFile {
		t.Fatalf("untouched lines changed:\n%s", out)
	}
	if !strings.Contains(out, "- [fact] toolong \n\n## Decisions") && !strings.Contains(out, added+"\n\n## Decisions") {
		t.Fatalf("placement:\n%s", out)
	}
	// Replacing an existing hand-written key inserts history first.
	out2, _ := Merge(handFile, []Item{fact("base url", "http://n")}, "2026-02-01")
	if !strings.Contains(out2, "http://n (since 2026-02-01)\n  - was: http://x (2026-02-01 to 2026-02-01)\n  - was: http://y") {
		t.Fatal(out2)
	}
}

func TestParseItemLeavesForeignLines(t *testing.T) {
	for _, l := range []string{"- [ ] x", "- [x] y", "- [/] y", "- [>] y", "- [?] y", "- [[Target]] z", "- [fact](http://a) b", "[00:00:11] hi", "- [idea] q", "- [fact] "} {
		if _, ok := ParseItem(l); ok {
			t.Errorf("owned %q", l)
		}
	}
	it, ok := ParseItem("- [decision] early bird price: ₹1,999 #pricing #x (since 2026-01-02)")
	if !ok || it.Key != "early bird price" || it.Value != "₹1,999" || len(it.Tags) != 2 || it.Since != "2026-01-02" {
		t.Fatalf("%+v", it)
	}
	if it, _ := ParseItem("- [fact] see http://x"); it.Key != "" {
		t.Fatal("url taken as key")
	}
}

func isolate(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
}

func TestUpdateMasksSecretKeepsEmail(t *testing.T) {
	isolate(t)
	res, err := Update("demo", []Item{fact("contact", "me@example.com key sk-ant-abcdefghijklmnopqrstuvwxyz0123")})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := File("demo")
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "sk-ant") || !strings.Contains(string(data), "me@example.com") || strings.Join(res.Redacted, ",") != "anthropic-key" {
		t.Fatalf("%v\n%s", res.Redacted, data)
	}
}

func TestUpdateRejects(t *testing.T) {
	isolate(t)
	for name, it := range map[string]Item{
		"pem":     fact("k", "-----BEGIN RSA PRIVATE KEY----- abc"),
		"empty":   fact("k", "  "),
		"long":    fact("k", strings.Repeat("x", 301)),
		"newline": fact("k", "a\nb"),
		"badkey":  fact("a:b", "v"),
	} {
		if _, err := Update("demo", []Item{it}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if p, _ := File("demo"); fileExists(p) {
		t.Fatal("file written for rejected items")
	}
	// <private> spans are stripped before saving; an unclosed tag hides the rest.
	if _, err := Update("demo", []Item{fact("k", "keep <private>hide</private> this")}); err != nil {
		t.Fatal(err)
	}
	p, _ := File("demo")
	data, _ := os.ReadFile(p)
	if strings.Contains(string(data), "hide") || !strings.Contains(string(data), "k: keep  this") {
		t.Fatal(string(data))
	}
	if _, err := Update("demo", []Item{fact("j", "a <private>never closed")}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(p)
	if strings.Contains(string(data), "never closed") {
		t.Fatal("unclosed private leaked")
	}
}

func TestConcurrentUpdates(t *testing.T) {
	isolate(t)
	var wg sync.WaitGroup
	for _, k := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Update("demo", []Item{fact(k, "v-"+k)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	items, err := Current("demo")
	if err != nil || len(items) != 4 {
		t.Fatalf("%v %+v", err, items)
	}
}

func TestForget(t *testing.T) {
	isolate(t)
	if _, err := Update("demo", []Item{fact("a", "1"), fact("b", "2"), {Kind: "user", Key: "name", Value: "Jo"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget("demo", "B"); err != nil {
		t.Fatal(err)
	}
	p, _ := File("demo")
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "\n\n  - was: 2 (") || !strings.Contains(string(data), ", retired)") {
		t.Fatal(string(data))
	}
	items, _ := Current("demo")
	for _, it := range items {
		if it.Key == "b" {
			t.Fatal("b still current")
		}
	}
	before, _ := os.ReadFile(p)
	if _, err := Forget("demo", "nope"); err == nil {
		t.Fatal("unknown key accepted")
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("file changed on unknown key")
	}
	if _, err := Forget("demo", "name"); err != nil { // user.md
		t.Fatal(err)
	}
}

func TestProjectNamedUserHasOwnFileAndMigrates(t *testing.T) {
	isolate(t)
	dir, _ := Dir()
	pf, _ := File("user")
	uf, _ := UserFile()
	if pf == uf {
		t.Fatal("project user shares user.md")
	}
	os.MkdirAll(dir, 0o700)
	os.WriteFile(dir+"/demo.md", []byte("old"), 0o600)
	os.WriteFile(dir+"/user.md", []byte("keep"), 0o600)
	p, _ := File("demo")
	if b, err := os.ReadFile(p); err != nil || string(b) != "old" {
		t.Fatalf("not migrated: %v %q", err, b)
	}
	File("user")
	if b, _ := os.ReadFile(dir + "/user.md"); string(b) != "keep" {
		t.Fatal("user.md moved")
	}
	if p, _ := File(`a:b*c?"d<e>f|g`); strings.ContainsAny(strings.TrimPrefix(p, dir), `:*?"<>|`) {
		t.Fatalf("unsafe name %s", p)
	}
}

func TestHashInValueIsNotATag(t *testing.T) {
	it, ok := ParseItem("- [fact] color: #ff0000 (since 2026-01-01)")
	if !ok || it.Key != "color" || it.Value != "#ff0000" || len(it.Tags) != 0 {
		t.Fatalf("%+v", it)
	}
	// "see #42" saved directly reads back stable: saving it twice is a no-op
	doc, _ := Merge("", []Item{{Kind: "fact", Key: "issue", Value: "see #42"}}, "2026-01-01")
	if !strings.Contains(doc, "- [fact] issue: see #42 (since") {
		t.Fatal(doc)
	}
	if out, res := Merge(doc, []Item{{Kind: "fact", Key: "issue", Value: "see #42"}}, "2026-02-01"); out != doc || len(res.Unchanged) != 1 {
		t.Fatalf("not idempotent:\n%s", out)
	}
}

func TestBadKeyIsInvalid(t *testing.T) {
	for _, k := range []string{"a:b", strings.Repeat("k", 61), "<private>x</private>"} {
		if _, _, err := Clean(Item{Kind: "fact", Key: k, Value: "v"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("key %q: %v", k, err)
		}
	}
}
