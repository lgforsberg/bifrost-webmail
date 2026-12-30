package handlers

import "time"

// A time is put on the page twice: as the instant it names (isoTime), which
// static/js/times.js rewrites in the reader's own time zone and language,
// and as text for a browser that runs no script (formatDate), in UTC so
// that it at least does not depend on where the sender was.

// formatDate is the short form used in lists: the time today, the day this
// year, the full date before that.
func formatDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now := t.UTC(), time.Now().UTC()
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	}
	return t.Format("2 Jan 2006")
}

// isoTime is the instant itself, for a <time datetime="…"> attribute.
func isoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
