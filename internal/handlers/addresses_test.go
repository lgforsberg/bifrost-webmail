package handlers

import (
	"reflect"
	"strings"
	"testing"

	maillib "github.com/lgforsberg/bifrost/mail"
)

func TestParseAddressList(t *testing.T) {
	a := func(name, addr string) maillib.Address { return maillib.Address{Name: name, Address: addr} }
	for _, tc := range []struct {
		in   string
		want []maillib.Address
	}{
		{"", nil},
		{"  ", nil},
		{"eva@example.com", []maillib.Address{a("", "eva@example.com")}},
		{"eva@example.com, alex@example.com", []maillib.Address{a("", "eva@example.com"), a("", "alex@example.com")}},
		// A comma inside a quoted name belongs to the name.
		{`"Family, Alex" <alex@example.com>, eva@example.com`,
			[]maillib.Address{a("Family, Alex", "alex@example.com"), a("", "eva@example.com")}},
		{`Eva Forsberg <eva@example.com>`, []maillib.Address{a("Eva Forsberg", "eva@example.com")}},
		{`Åsa Öberg <asa@example.com>`, []maillib.Address{a("Åsa Öberg", "asa@example.com")}},
		// Semicolons, trailing separators and line breaks, as people paste them.
		{"eva@example.com; alex@example.com;", []maillib.Address{a("", "eva@example.com"), a("", "alex@example.com")}},
		{"eva@example.com,\n alex@example.com, ,", []maillib.Address{a("", "eva@example.com"), a("", "alex@example.com")}},
		{`"Semi; Colon" <s@example.com>; eva@example.com`, []maillib.Address{a("Semi; Colon", "s@example.com"), a("", "eva@example.com")}},
		{"<eva@example.com>", []maillib.Address{a("", "eva@example.com")}},
	} {
		got, err := parseAddressList(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q:\n got %+v\nwant %+v", tc.in, got, tc.want)
		}
	}

	for in, mention := range map[string]string{
		"eva":                                "eva",
		"eva@example.com, alex":              "alex",
		"eva@example.com alex@example.com":   "eva@example.com alex@example.com",
		"Eva <eva@>":                         "Eva <eva@>",
		"eva@example.com, @example.com":      "@example.com",
		"a@b.example\r\nBcc: x@evil.example": "Bcc",
	} {
		_, err := parseAddressList(in)
		if err == nil {
			t.Errorf("%q: accepted", in)
			continue
		}
		if !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: error %q does not name %q", in, err, mention)
		}
	}
}

func TestFormatAddressListRoundTrips(t *testing.T) {
	list := []maillib.Address{
		{Name: "Family, Alex", Address: "alex@example.com"},
		{Name: "", Address: "eva@example.com"},
		{Name: `Dr. "Bones" McCoy`, Address: "bones@example.com"},
		{Name: "Åsa Öberg", Address: "asa@example.com"},
		{Name: "eva@example.com", Address: "eva2@example.com"},
		{Name: "nobody", Address: ""},
	}
	s := formatAddressList(list)
	want := `"Family, Alex" <alex@example.com>, eva@example.com, "Dr. \"Bones\" McCoy" <bones@example.com>, Åsa Öberg <asa@example.com>, "eva@example.com" <eva2@example.com>`
	if s != want {
		t.Errorf("format:\n got %s\nwant %s", s, want)
	}
	back, err := parseAddressList(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 5 || back[0].Name != "Family, Alex" || back[2].Name != `Dr. "Bones" McCoy` || back[4].Address != "eva2@example.com" {
		t.Errorf("round trip: %+v", back)
	}
}
