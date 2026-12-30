package handlers

import "time"

func formatDate(t time.Time) string {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	if t.After(today) {
		return t.Format("3:04 PM")
	}

	thisYear := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())
	if t.After(thisYear) {
		return t.Format("Jan 2")
	}

	return t.Format("Jan 2, 2006")
}
