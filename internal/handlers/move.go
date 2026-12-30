package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	maillib "github.com/lgforsberg/bifrost/mail"
)

// maxMoveUIDs bounds one move request. A selection is the rows on screen,
// which "Load more" grows fifty at a time.
const maxMoveUIDs = 1000

// moveResult is the answer to POST /messages/move, read by mailactions.js.
type moveResult struct {
	Moved     []uint32 `json:"moved"`
	Folder    string   `json:"folder,omitempty"` // where the messages went; empty when erased
	Label     string   `json:"label"`            // that folder as the sidebar names it
	Permanent bool     `json:"permanent,omitempty"`
}

// MoveMessages files messages in another folder. It serves drag and drop, the
// Move to… menu and the Archive and Delete actions, for one message or a
// selection.
//
// Form fields: folder (where the messages are), uids (comma-separated), and
// either role (inbox, sent, archive, trash, junk) or target (a folder name).
// A role finds its folder the way the sidebar does. Archive and Trash are
// created if the account has neither, and moving to Trash from Trash erases
// the messages, as Delete does everywhere.
func (h *Handlers) MoveMessages(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		moveError(w, http.StatusBadRequest, "Bad request")
		return
	}
	folder := r.FormValue("folder")
	role := r.FormValue("role")
	target := r.FormValue("target")
	uids, err := parseUIDs(r.FormValue("uids"))
	switch {
	case err != nil:
		moveError(w, http.StatusBadRequest, err.Error())
		return
	case folder == "":
		moveError(w, http.StatusBadRequest, "No folder given")
		return
	case (role == "") == (target == ""):
		moveError(w, http.StatusBadRequest, "Give either a role or a target folder")
		return
	case role != "" && (role == roleDrafts || roleLabels[role] == ""):
		moveError(w, http.StatusBadRequest, "Messages can't be moved there")
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]
	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		moveError(w, http.StatusServiceUnavailable, "Could not connect to the mail server")
		return
	}
	defer client.Close()
	ctx := r.Context()

	result := moveResult{Moved: uids}
	switch role {
	case roleTrash:
		movedTo, err := maillib.TrashMessages(ctx, client, folder, uids)
		if err != nil {
			h.moveFailed(w, folder, "Trash", uids, err)
			return
		}
		result.Folder, result.Label, result.Permanent = movedTo, roleLabels[roleTrash], movedTo == ""
		writeJSON(w, result)
		return
	case roleArchive:
		fs := h.listFolders(ctx, client)
		if fs.byRole[roleArchive] != "" && fs.byRole[roleArchive] == folder {
			result.Moved = []uint32{}
		} else if err := maillib.Archive(ctx, client, folder, uids); err != nil {
			h.moveFailed(w, folder, "Archive", uids, err)
			return
		}
		result.Folder, result.Label = fs.byRole[roleArchive], roleLabels[roleArchive]
		if result.Folder == "" {
			result.Folder = "Archive" // just created by mail.Archive
		}
		writeJSON(w, result)
		return
	}

	fs := h.listFolders(ctx, client)
	var dest maillib.Folder
	if role != "" {
		name := fs.byRole[role]
		if name == "" {
			moveError(w, http.StatusNotFound, "This account has no "+roleLabels[role]+" folder")
			return
		}
		dest, _ = fs.get(name)
		dest.Name = name
	} else {
		f, ok := fs.get(target)
		if !ok {
			moveError(w, http.StatusNotFound, "There is no folder called "+target)
			return
		}
		if hasAttr(f, `\Noselect`) {
			moveError(w, http.StatusBadRequest, target+" can't hold messages")
			return
		}
		dest = f
	}
	result.Folder = dest.Name
	result.Label = folderLabel(dest.Name, fs.roleOf(dest.Name), dest.Delimiter)

	if sameFolder(dest.Name, folder) {
		result.Moved = []uint32{}
		writeJSON(w, result)
		return
	}
	if err := client.MoveMessages(ctx, uids, folder, dest.Name); err != nil {
		h.moveFailed(w, folder, dest.Name, uids, err)
		return
	}
	writeJSON(w, result)
}

func (h *Handlers) moveFailed(w http.ResponseWriter, from, to string, uids []uint32, err error) {
	h.logger.Error("move messages", "from", from, "to", to, "count", len(uids), "err", err)
	status := http.StatusInternalServerError
	if errors.Is(err, maillib.ErrNotFound) {
		status = http.StatusNotFound
	}
	moveError(w, status, "The messages could not be moved to "+to)
}

func sameFolder(a, b string) bool {
	if strings.EqualFold(a, "INBOX") && strings.EqualFold(b, "INBOX") {
		return true
	}
	return a == b
}

// parseUIDs reads a comma-separated list of message UIDs, dropping repeats.
func parseUIDs(s string) ([]uint32, error) {
	var uids []uint32
	seen := map[uint32]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || n == 0 {
			return nil, errors.New("Invalid message number " + strconv.Quote(part))
		}
		if !seen[uint32(n)] {
			seen[uint32(n)] = true
			uids = append(uids, uint32(n))
		}
	}
	if len(uids) == 0 {
		return nil, errors.New("No messages given")
	}
	if len(uids) > maxMoveUIDs {
		return nil, errors.New("Too many messages at once")
	}
	return uids, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func moveError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
