// Package redact masks secrets and PII.
package redact

import (
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Redaction runs on transcript text before it is trimmed and sent to the
// summarizer. Hits are rule names, one per match, never the matched values.
//
// Layers: env values, then pattern rules, then high-entropy tokens.
// Rules are modelled on gitleaks' rule list (MIT); no code is copied.

var envKeyRe = regexp.MustCompile(`(?i)KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH|BEARER|PRIVATE`)

type envSecret struct{ name, value string }

// The environment is read once per process. Tests reset it with resetEnvSecrets.
var (
	envOnce    sync.Once
	envSecrets []envSecret
)

func loadEnvSecrets() []envSecret {
	envOnce.Do(func() {
		for _, kv := range os.Environ() {
			name, value, ok := strings.Cut(kv, "=")
			if !ok || len(value) < 8 || !envKeyRe.MatchString(name) {
				continue
			}
			envSecrets = append(envSecrets, envSecret{name, value})
		}
		// Longest first, so a value is never masked as part of a longer one.
		sort.Slice(envSecrets, func(i, j int) bool { return len(envSecrets[i].value) > len(envSecrets[j].value) })
	})
	return envSecrets
}

func ResetEnvSecrets() {
	envOnce = sync.Once{}
	envSecrets = nil
}

type rule struct {
	name string
	re   *regexp.Regexp
	repl string // may refer to groups with ${1}
}

var patternRules = []rule{
	{"pem-private-key", regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`), "[REDACTED:pem-private-key]"},
	// Runs after pem-private-key: what is left is a BEGIN line with no END, so masking may be incomplete.
	{"pem-partial", regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*\z`), "[REDACTED:pem-partial]"},
	{"url-credentials", regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^\s/:@]+:[^\s/@]+@`), "${1}[REDACTED:url-credentials]@"},
	{"bearer", regexp.MustCompile(`(?i)(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`), "${1} [REDACTED:bearer]"},
	{"authorization", regexp.MustCompile(`(?i)(authorization:)[ \t]*[^\r\n]+`), "${1} [REDACTED:authorization]"},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "[REDACTED:jwt]"},
	{"anthropic-key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`), "[REDACTED:anthropic-key]"},
	{"openrouter-key", regexp.MustCompile(`\bsk-or-[A-Za-z0-9_-]{20,}`), "[REDACTED:openrouter-key]"},
	{"openai-key", regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{20,}`), "[REDACTED:openai-key]"},
	{"github-token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), "[REDACTED:github-token]"},
	{"aws-access-key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[REDACTED:aws-access-key]"},
	{"google-api-key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), "[REDACTED:google-api-key]"},
	{"slack-token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "[REDACTED:slack-token]"},
	{"stripe-key", regexp.MustCompile(`\b(?:sk|rk)_live_[A-Za-z0-9]{10,}`), "[REDACTED:stripe-key]"},
	// Keeps the name and the quotes; masks only the quoted value.
	{"assignment", regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:key|token|secret|password|passwd|credential)[A-Za-z0-9_.-]*["']?[ \t]*[:=][ \t]*["'])[^"'\r\n]{8,}(["'])`), "${1}[REDACTED:assignment]${2}"},
	{"email", regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[REDACTED:email]"},
	// International format only: a leading + and a country code.
	{"phone", regexp.MustCompile(`\+[1-9][0-9]{7,14}\b|\+[1-9][0-9]{0,2}(?:[ -][0-9]{2,5}){2,4}`), "[REDACTED:phone]"},
}

var (
	tokenRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{32,}`)
	shaRe   = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	uuidRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Redact masks secrets and PII in text. hits has one rule name per masked match.
func Redact(text string) (out string, hits []string) {
	return RedactNoted(text, nil)
}

// noteFunc receives each match with the 20 characters of text before and after it.
// The match itself is not passed, so callers never see the value.
type noteFunc func(rule, before, after string)

// RedactNoted is redact, and calls note (when not nil) for each match before it is masked.
func RedactNoted(text string, note noteFunc) (out string, hits []string) {
	return redact(text, note, false)
}

// RedactSecrets is Redact without the email and phone rules, for local files that hold the user's own details.
func RedactSecrets(text string) (out string, hits []string) {
	return redact(text, nil, true)
}

func redact(text string, note noteFunc, keepPII bool) (out string, hits []string) {
	report := func(rule string, start, end int) {
		hits = append(hits, rule)
		if note != nil {
			before, after := Around(text, start, end)
			note(rule, before, after)
		}
	}
	for _, e := range loadEnvSecrets() {
		for pos := 0; ; {
			i := strings.Index(text[pos:], e.value)
			if i < 0 {
				break
			}
			report("env:"+e.name, pos+i, pos+i+len(e.value))
			pos += i + len(e.value)
		}
		text = strings.ReplaceAll(text, e.value, "[REDACTED:"+e.name+"]")
	}
	for _, r := range patternRules {
		if keepPII && (r.name == "email" || r.name == "phone") {
			continue
		}
		for _, m := range r.re.FindAllStringIndex(text, -1) {
			report(r.name, m[0], m[1])
		}
		text = r.re.ReplaceAllString(text, r.repl)
	}
	for _, m := range tokenRe.FindAllStringIndex(text, -1) {
		if highEntropy(text[m[0]:m[1]]) {
			report("entropy", m[0], m[1])
		}
	}
	text = tokenRe.ReplaceAllStringFunc(text, func(tok string) string {
		if !highEntropy(tok) {
			return tok
		}
		return "[REDACTED:entropy]"
	})
	return text, hits
}

// Around returns up to 20 characters before text[start:end] and after it, cut on rune boundaries.
func Around(text string, start, end int) (string, string) {
	lo := max(start-20, 0)
	for lo < start && !utf8.RuneStart(text[lo]) {
		lo++
	}
	hi := min(end+20, len(text))
	for hi > end && hi < len(text) && !utf8.RuneStart(text[hi]) {
		hi--
	}
	return text[lo:start], text[end:hi]
}

// highEntropy reports whether a token looks like a random secret. Plain words
// (no digit) and git SHAs, UUIDs and file paths are not secrets.
func highEntropy(tok string) bool {
	if shaRe.MatchString(tok) || uuidRe.MatchString(tok) || looksLikePath(tok) {
		return false
	}
	if !hasDigit(tok) || !hasLetter(tok) {
		return false
	}
	return shannon(tok) > 4.0
}

// looksLikePath is true for a token with a slash, unless one of its segments
// mixes upper case and digits, which is typical of a key (for example an AWS
// secret) and not of a path segment.
func looksLikePath(tok string) bool {
	if !strings.Contains(tok, "/") {
		return false
	}
	for _, seg := range strings.Split(tok, "/") {
		if hasUpper(seg) && hasDigit(seg) {
			return false
		}
	}
	return true
}

func shannon(s string) float64 {
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	h := 0.0
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			h -= p * math.Log2(p)
		}
	}
	return h
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }
func hasUpper(s string) bool { return strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") }
func hasLetter(s string) bool {
	return strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

// HitSummary renders hit counts per rule for the log, for example "email=2 entropy=1".
func HitSummary(hits []string) string {
	if len(hits) == 0 {
		return "none"
	}
	counts := map[string]int{}
	for _, h := range hits {
		counts[h]++
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n + "=" + strconv.Itoa(counts[n])
	}
	return strings.Join(parts, " ")
}
