package handlers

import (
	"testing"

	maillib "github.com/lgforsberg/bifrost/mail"
)

func TestResolveFolders(t *testing.T) {
	t.Run("special-use attributes win over names", func(t *testing.T) {
		fs := resolveFolders([]maillib.Folder{
			{Name: "INBOX"},
			{Name: "Sent"}, // an old folder imported from elsewhere
			{Name: "Skickat", Attributes: []string{`\Sent`}},
			{Name: "Papperskorg", Attributes: []string{`\Trash`}},
		})
		if fs.byRole[roleSent] != "Skickat" || fs.byRole[roleTrash] != "Papperskorg" {
			t.Errorf("byRole = %v", fs.byRole)
		}
		if fs.roleOf("Sent") != "" {
			t.Error(`"Sent" should be an ordinary folder when another carries \Sent`)
		}
	})
	t.Run("Stalwart's default names without attributes", func(t *testing.T) {
		fs := resolveFolders([]maillib.Folder{
			{Name: "INBOX"}, {Name: "Drafts"}, {Name: "Sent Items"}, {Name: "Deleted Items"}, {Name: "Junk Mail"},
		})
		want := map[string]string{roleInbox: "INBOX", roleDrafts: "Drafts", roleSent: "Sent Items", roleTrash: "Deleted Items", roleJunk: "Junk Mail"}
		for role, name := range want {
			if fs.byRole[role] != name {
				t.Errorf("%s = %q, want %q", role, fs.byRole[role], name)
			}
		}
		if fs.byRole[roleArchive] != "" {
			t.Errorf("archive = %q, want none", fs.byRole[roleArchive])
		}
	})
}

func TestSidebarTree(t *testing.T) {
	fs := resolveFolders([]maillib.Folder{
		{Name: "INBOX", Delimiter: "/"},
		{Name: "INBOX/Receipts", Delimiter: "/"},
		{Name: "Sent Items", Delimiter: "/"},
		{Name: "Family Stuff", Delimiter: "/"},
		{Name: "Family/Photos", Delimiter: "/"},
		{Name: "Family", Delimiter: "/", Attributes: []string{`\Noselect`}},
		{Name: "Old/2019/Tax", Delimiter: "/"},
	})
	got := sidebarTree(fs)
	want := []sidebarFolder{
		{Name: "Family", Label: "Family", Path: "/folder/Family", Depth: 0, Selectable: false},
		{Name: "Family/Photos", Label: "Photos", Path: "/folder/Family%2FPhotos", Depth: 1, Selectable: true},
		{Name: "Family Stuff", Label: "Family Stuff", Path: "/folder/Family%20Stuff", Depth: 0, Selectable: true},
		{Name: "INBOX/Receipts", Label: "Inbox / Receipts", Path: "/folder/INBOX%2FReceipts", Depth: 0, Selectable: true},
		{Name: "Old/2019/Tax", Label: "Old / 2019 / Tax", Path: "/folder/Old%2F2019%2FTax", Depth: 0, Selectable: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d folders: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v\n     want %+v", i, got[i], want[i])
		}
	}
}

func TestParseUIDs(t *testing.T) {
	if got, err := parseUIDs("3, 4,3,,9"); err != nil || len(got) != 3 {
		t.Errorf("got %v, %v", got, err)
	}
	for _, bad := range []string{"", "0", "-1", "a", "4294967296"} {
		if _, err := parseUIDs(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestFolderLabel(t *testing.T) {
	for _, tc := range []struct{ folder, role, delim, want string }{
		{"INBOX", "", "", "Inbox"},
		{"Inbox", roleInbox, "/", "Inbox"},
		{"Deleted Items", roleTrash, "/", "Trash"},
		{"Lists/Exakt", "", "/", "Lists / Exakt"},
		{"Lists/Exakt", "", "", "Lists/Exakt"},
	} {
		if got := folderLabel(tc.folder, tc.role, tc.delim); got != tc.want {
			t.Errorf("folderLabel(%q, %q, %q) = %q, want %q", tc.folder, tc.role, tc.delim, got, tc.want)
		}
	}
}
