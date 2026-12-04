package main

import (
	"regexp"
	"strings"
	"time"
)

// now is the clock. Tests replace it to move time.
var now = time.Now

// seenRe matches the "(seen YYYY-MM-DD)" marker that ends a brief bullet.
var seenRe = regexp.MustCompile(`[ \t]*\(seen (\d{4}-\d{2}-\d{2})\)[ \t]*$`)

// stripSeen removes the seen markers from each line. Inject uses it to save tokens.
func stripSeen(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = seenRe.ReplaceAllString(l, "")
	}
	return strings.Join(lines, "\n")
}

// dayOf returns the calendar day of t, at midnight UTC, so day differences are whole days.
func dayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// daysBetween is the number of whole days from earlier to later.
func daysBetween(earlier, later time.Time) int {
	return int(dayOf(later).Sub(dayOf(earlier)).Hours() / 24)
}

// freshEnough reports whether an observation is recent enough for Recent memory. A row
// without a readable created_at is kept, since there is no date to judge it by.
func freshEnough(o observation, cfg Config, today time.Time) bool {
	if len(o.CreatedAt) < 10 {
		return true
	}
	created, err := time.Parse("2006-01-02", o.CreatedAt[:10])
	if err != nil {
		return true
	}
	return daysBetween(created, today) <= cfg.Fade.RecentMaxAgeDays
}

// applyFade is code's part of the brief merge; the model only refreshes markers.
// Every bullet gets a seen marker (today, if it has none). A bullet in a section
// that is not in fade.brief_keep is dropped when its marker is older than
// fade.brief_fade_days. A dropped bullet takes its indented continuation lines with it.
func applyFade(brief string, cfg Config, today time.Time) string {
	todayStr := today.Format("2006-01-02")
	keep := func(section string) bool {
		for _, k := range cfg.Fade.BriefKeep {
			if strings.EqualFold(k, section) {
				return true
			}
		}
		return false
	}
	var out []string
	section := ""
	dropping := false
	for _, line := range strings.Split(brief, "\n") {
		if strings.HasPrefix(line, "## ") {
			section = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			dropping = false
			out = append(out, line)
			continue
		}
		if isBullet(line) {
			dropping = false
			m := seenRe.FindStringSubmatch(line)
			if m == nil {
				out = append(out, strings.TrimRight(line, " \t")+" (seen "+todayStr+")")
				continue
			}
			if !keep(section) {
				seen, err := time.Parse("2006-01-02", m[1])
				if err == nil && daysBetween(seen, today) > cfg.Fade.BriefFadeDays {
					dropping = true
					continue
				}
			}
			out = append(out, line)
			continue
		}
		if dropping && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			continue
		}
		dropping = false
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func isBullet(line string) bool {
	return strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")
}
