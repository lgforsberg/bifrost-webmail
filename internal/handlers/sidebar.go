package handlers

import (
	"net/http"
	"slices"
	"strings"
)

// sidebarFolder is one entry in the sidebar's Folders section.
type sidebarFolder struct {
	Name       string // the server's name, used in URLs and moves
	Label      string // what the sidebar shows
	Path       string
	Depth      int
	Selectable bool
}

// SidebarFolders renders the Folders section: every folder except the inbox
// and those with a fixed place in the sidebar (Drafts, Sent, Archive, Trash,
// Junk), as a tree. Each folder is a drop target for dragged messages.
func (h *Handlers) SidebarFolders(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil || len(sess.Accounts) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}

	acct := &sess.Accounts[sess.ActiveIdx]
	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		h.logger.Error("sidebar folders connect", "err", err)
		w.WriteHeader(http.StatusOK)
		return
	}
	defer client.Close()

	folders, err := client.ListFolders(r.Context())
	if err != nil {
		h.logger.Error("sidebar folders list", "err", err)
		w.WriteHeader(http.StatusOK)
		return
	}

	h.renderBlock(w, "sidebar-folders", sidebarTree(resolveFolders(folders)))
}

// sidebarTree orders the ordinary folders parent-first and works out how far
// each is indented. A folder under one that the sidebar shows elsewhere
// ("INBOX/Receipts") names that parent instead, since it has no parent row
// to sit under.
func sidebarTree(fs folderSet) []sidebarFolder {
	type entry struct {
		name, delim string
		segments    []string
		selectable  bool
	}
	var entries []entry
	shown := map[string]bool{}
	for _, f := range fs.all {
		if fs.roleOf(f.Name) != "" {
			continue
		}
		segs := []string{f.Name}
		if f.Delimiter != "" {
			segs = strings.Split(f.Name, f.Delimiter)
		}
		entries = append(entries, entry{name: f.Name, delim: f.Delimiter, segments: segs, selectable: !hasAttr(f, `\Noselect`) && !hasAttr(f, `\NonExistent`)})
		shown[f.Name] = true
	}
	// Segment by segment, so "Family/Photos" follows "Family" rather than
	// "Family Stuff".
	slices.SortFunc(entries, func(a, b entry) int {
		return slices.CompareFunc(a.segments, b.segments, func(x, y string) int {
			return strings.Compare(strings.ToLower(x), strings.ToLower(y))
		})
	})

	out := make([]sidebarFolder, 0, len(entries))
	for _, e := range entries {
		depth := 0
		label := e.segments[len(e.segments)-1]
		for i := len(e.segments) - 1; i > 0; i-- {
			parent := strings.Join(e.segments[:i], e.delim)
			if shown[parent] {
				depth++
				continue
			}
			if role := fs.roleOf(parent); role != "" {
				label = roleLabels[role] + " / " + label
			} else {
				label = e.segments[i-1] + " / " + label
			}
		}
		out = append(out, sidebarFolder{
			Name:       e.name,
			Label:      label,
			Path:       folderPath(e.name),
			Depth:      depth,
			Selectable: e.selectable,
		})
	}
	return out
}
