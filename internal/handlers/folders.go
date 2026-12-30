package handlers

import (
	"context"
	"net/url"
	"slices"
	"strings"

	maillib "github.com/lgforsberg/bifrost/mail"
)

// Folder roles. A role is what a folder is for; the name is whatever the
// server calls it. Stalwart, for one, creates "Sent Items", "Deleted Items"
// and "Junk Mail", and no Archive at all until something files mail there.
const (
	roleInbox   = "inbox"
	roleDrafts  = "drafts"
	roleSent    = "sent"
	roleArchive = "archive"
	roleTrash   = "trash"
	roleJunk    = "junk"
)

// roleAttrs maps each role but the inbox to its RFC 6154 special-use
// attribute.
var roleAttrs = map[string]string{
	roleDrafts:  `\Drafts`,
	roleSent:    `\Sent`,
	roleArchive: `\Archive`,
	roleTrash:   `\Trash`,
	roleJunk:    `\Junk`,
}

// roleFallbacks are the conventional names tried when no folder carries the
// attribute. For Trash and Archive they match the bifrost library's own list,
// so a role here names the folder that mail.TrashMessages and mail.Archive
// will use. Junk adds Stalwart's "Junk Mail", which the library lacks; only
// the webmail resolves Junk.
var roleFallbacks = map[string][]string{
	roleArchive: {"Archive", "Archives"},
	roleSent:    {"Sent", "Sent Messages", "Sent Items"},
	roleDrafts:  {"Drafts", "Draft"},
	roleTrash:   {"Trash", "Deleted Items", "Deleted Messages"},
	roleJunk:    {"Junk", "Spam", "Junk Mail", "Junk E-mail"},
}

var roleLabels = map[string]string{
	roleInbox:   "Inbox",
	roleDrafts:  "Drafts",
	roleSent:    "Sent",
	roleArchive: "Archive",
	roleTrash:   "Trash",
	roleJunk:    "Junk",
}

// folderSet is one LIST of the account's folders with the roles resolved.
type folderSet struct {
	all    []maillib.Folder
	byRole map[string]string // role → folder name; missing when the server has none
}

// resolveFolders works out which folder plays which role: a special-use
// attribute first, because the server knows best and localized names defeat
// any list of English ones, then the conventional names.
func resolveFolders(folders []maillib.Folder) folderSet {
	fs := folderSet{all: folders, byRole: map[string]string{}}
	for _, f := range folders {
		if strings.EqualFold(f.Name, "INBOX") {
			fs.byRole[roleInbox] = f.Name
			break
		}
	}
	if fs.byRole[roleInbox] == "" {
		fs.byRole[roleInbox] = "INBOX"
	}

	for role, attr := range roleAttrs {
		if name, ok := folderWithAttr(folders, attr); ok {
			fs.byRole[role] = name
			continue
		}
		for _, candidate := range roleFallbacks[role] {
			if name, ok := folderNamed(folders, candidate); ok {
				fs.byRole[role] = name
				break
			}
		}
	}
	return fs
}

func folderWithAttr(folders []maillib.Folder, attr string) (string, bool) {
	for _, f := range folders {
		if hasAttr(f, attr) {
			return f.Name, true
		}
	}
	return "", false
}

func folderNamed(folders []maillib.Folder, name string) (string, bool) {
	for _, f := range folders {
		if strings.EqualFold(f.Name, name) {
			return f.Name, true
		}
	}
	return "", false
}

func hasAttr(f maillib.Folder, attr string) bool {
	return slices.ContainsFunc(f.Attributes, func(a string) bool { return strings.EqualFold(a, attr) })
}

// roleOf names the role folder plays, or "" for an ordinary folder.
func (fs folderSet) roleOf(folder string) string {
	if strings.EqualFold(folder, "INBOX") {
		return roleInbox
	}
	for role, name := range fs.byRole {
		if name == folder {
			return role
		}
	}
	return ""
}

// get returns the folder with this exact name, as listed.
func (fs folderSet) get(name string) (maillib.Folder, bool) {
	for _, f := range fs.all {
		if f.Name == name || (strings.EqualFold(name, "INBOX") && strings.EqualFold(f.Name, "INBOX")) {
			return f, true
		}
	}
	return maillib.Folder{}, false
}

// listFolders reads the account's folders. A failure leaves an empty set
// whose inbox still resolves, so a page can carry on without the extras.
func (h *Handlers) listFolders(ctx context.Context, client *maillib.IMAPClient) folderSet {
	folders, err := client.ListFolders(ctx)
	if err != nil {
		h.logger.Error("list folders", "err", err)
	}
	return resolveFolders(folders)
}

// folderLabel is how a folder is named on screen: its role's name, or its
// own with the hierarchy shown as "Parent / Child".
func folderLabel(folder, role, delim string) string {
	if label, ok := roleLabels[role]; ok {
		return label
	}
	// INBOX is the inbox on every server (RFC 3501), even before anything
	// has listed the folders to say so.
	if strings.EqualFold(folder, "INBOX") {
		return roleLabels[roleInbox]
	}
	if delim != "" {
		return strings.ReplaceAll(folder, delim, " / ")
	}
	return folder
}

// folderURL escapes a folder name as one path segment, "/" included, so
// "Family/Photos" stays a single segment of /folder/{folder}.
func folderURL(folder string) string {
	return url.PathEscape(folder)
}

// folderPath is the page that lists a folder.
func folderPath(folder string) string {
	if strings.EqualFold(folder, "INBOX") {
		return "/inbox"
	}
	return "/folder/" + folderURL(folder)
}

// rolePath is the page for a role, which finds the folder itself.
func rolePath(role string) string {
	return "/" + role
}
