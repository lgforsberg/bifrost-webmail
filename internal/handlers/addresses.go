package handlers

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"

	maillib "github.com/lgforsberg/bifrost/mail"
)

// parseAddressList reads what a person typed into To, Cc or Bcc: addresses
// separated by commas (or semicolons, as some clients write them), each
// either bare or with a name, as in
//
//	"Family, Alex" <alex@example.com>, eva@example.com
//
// A comma inside a quoted name is part of the name. An empty field is no
// addresses and no error.
func parseAddressList(raw string) ([]maillib.Address, error) {
	raw = strings.TrimSpace(separators(raw))
	raw = strings.TrimRight(raw, ", ")
	if raw == "" {
		return nil, nil
	}

	list, err := mail.ParseAddressList(raw)
	if err != nil {
		return nil, addressError(raw)
	}
	out := make([]maillib.Address, 0, len(list))
	for _, a := range list {
		if !plausibleAddress(a.Address) {
			return nil, fmt.Errorf("%q is not an email address", a.Address)
		}
		out = append(out, maillib.Address{Name: a.Name, Address: a.Address})
	}
	return out, nil
}

// separators turns the semicolons between addresses into commas and drops
// separators that separate nothing, leaving quoted names alone.
func separators(s string) string {
	var b strings.Builder
	quoted, escaped := false, false
	lastSep := true
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && (r == ';' || r == ',' || r == '\n' || r == '\r'):
			if !lastSep {
				b.WriteByte(',')
				lastSep = true
			}
			continue
		}
		if r != ' ' && r != '\t' {
			lastSep = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// addressError names the entry that could not be read, so the person does
// not have to find it in a long line.
func addressError(raw string) error {
	for _, part := range splitOutsideQuotes(raw) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if a, err := mail.ParseAddress(part); err != nil || !plausibleAddress(a.Address) {
			return fmt.Errorf("%q is not an email address", part)
		}
	}
	return errors.New("the addresses could not be read")
}

func splitOutsideQuotes(s string) []string {
	var parts []string
	quoted, escaped := false, false
	start := 0
	for i, r := range s {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && r == ',':
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// plausibleAddress is a last check on what the parser accepted: something
// on both sides of one "@", a dot-free or dotted domain, no spaces.
func plausibleAddress(addr string) bool {
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 || at == len(addr)-1 || len(addr) > 254 {
		return false
	}
	return !strings.ContainsAny(addr, " \t\r\n<>,;") && !strings.Contains(addr[at+1:], "@")
}

// formatAddressList writes addresses the way parseAddressList reads them,
// for a form field. Names stay readable: they are quoted where they need to
// be, never encoded.
func formatAddressList(list []maillib.Address) string {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		if strings.TrimSpace(a.Address) == "" {
			continue
		}
		parts = append(parts, formatAddress(a))
	}
	return strings.Join(parts, ", ")
}

func formatAddress(a maillib.Address) string {
	name := strings.TrimSpace(a.Name)
	if name == "" || strings.EqualFold(name, a.Address) {
		return a.Address
	}
	if strings.ContainsAny(name, `,;:<>@()[]"\.`) {
		name = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
	}
	return name + " <" + a.Address + ">"
}
