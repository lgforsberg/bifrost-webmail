package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/sanitize"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
	maillib "github.com/lgforsberg/bifrost/mail"
)

const (
	// maxAttachmentBytes is how much one message may carry in attachments,
	// uploaded and carried over together. Mail servers commonly refuse more
	// than about this once it is encoded.
	maxAttachmentBytes = 25 << 20
	// MaxComposeBytes bounds a whole Compose request: the attachments, the
	// text twice (plain and HTML) and the form around them.
	MaxComposeBytes = maxAttachmentBytes + (4 << 20)
	// composeDeadline is how long sending or saving may take, upload
	// included. The server's ordinary limits are sized for pages, not for
	// 25 MB over a phone connection.
	composeDeadline = 10 * time.Minute
)

// Compose modes.
const (
	modeNew      = "new"
	modeReply    = "reply"
	modeReplyAll = "replyall"
	modeForward  = "forward"
	modeDraft    = "draft"
)

// composeData is what compose.html starts from.
type composeData struct {
	Mode    string
	Heading string
	// Notice says what could not be loaded, when a reply, forward or draft
	// was asked for and the form is blank instead.
	Notice string
	// Info says something worth knowing about what was loaded.
	Info string

	To, Cc, Bcc, Subject string
	// Body is the text the editor starts from, quoted original included.
	// HTML is a draft's own formatted body, which the editor loads instead.
	Body string
	HTML string

	InReplyTo  string
	References string

	// The draft being edited, replaced on save and removed on send. Its
	// number in the Drafts folder; which folder that is, the server says.
	DraftUID uint32

	// Attachments the message starts with: a forwarded original's, or the
	// draft's own. They stay where they are, in AttFolder/AttUID, and are
	// picked up from there by position when the message is saved or sent.
	AttFolder   string
	AttUID      uint32
	Attachments []carriedAttachment

	MaxBytes int64
}

// carriedAttachment is an attachment a message already has.
type carriedAttachment struct {
	Index    int    `json:"index"`
	Filename string `json:"filename"`
	Size     string `json:"size"`
}

func carried(list []maillib.Attachment) []carriedAttachment {
	out := make([]carriedAttachment, len(list))
	for i, a := range list {
		out[i] = carriedAttachment{Index: i, Filename: attachmentName(a, i), Size: sizeLabel(attachmentSize(a))}
	}
	return out
}

func attachmentSize(a maillib.Attachment) int64 {
	if a.Size > 0 {
		return a.Size
	}
	return int64(len(a.Data))
}

// attachmentName is what an attachment is called on screen and when saved.
// Senders do leave the name out.
func attachmentName(a maillib.Attachment, index int) string {
	if name := strings.TrimSpace(a.Filename); name != "" {
		return name
	}
	return "attachment-" + strconv.Itoa(index+1)
}

func sizeLabel(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// ComposeForm shows the Compose page: blank, or started from a message
// (reply, reply all, forward) or from a draft.
func (h *Handlers) ComposeForm(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]
	q := r.URL.Query()

	cd := &composeData{
		Mode: modeNew, Heading: "Compose", MaxBytes: maxAttachmentBytes,
		// A mailto: link may prefill these.
		To: q.Get("to"), Cc: q.Get("cc"), Bcc: q.Get("bcc"), Subject: q.Get("subject"), Body: q.Get("body"),
	}

	var folder, uidParam string
	switch {
	case q.Get("reply_folder") != "":
		folder, uidParam = q.Get("reply_folder"), q.Get("reply_uid")
		cd.Mode, cd.Heading = modeReply, "Reply"
		if q.Get("reply_all") == "true" {
			cd.Mode, cd.Heading = modeReplyAll, "Reply all"
		}
	case q.Get("forward_folder") != "":
		folder, uidParam = q.Get("forward_folder"), q.Get("forward_uid")
		cd.Mode, cd.Heading = modeForward, "Forward"
	case q.Get("draft_uid") != "":
		// Only the number: which folder holds drafts is the server's to
		// say (see startFrom), not the link's.
		uidParam = q.Get("draft_uid")
		cd.Mode, cd.Heading = modeDraft, "Edit draft"
	}

	if cd.Mode != modeNew {
		if err := h.startFrom(r.Context(), acct, cd, folder, uidParam); err != nil {
			h.logger.Error("compose: loading the message to start from", "mode", cd.Mode, "err", err)
			notice := "The message could not be loaded, so this starts empty."
			if text := tooLarge(err); text != "" {
				notice = text + " This starts empty."
			}
			*cd = composeData{Mode: modeNew, Heading: "Compose", MaxBytes: maxAttachmentBytes, Notice: notice}
		}
	}

	h.render(w, r, "compose.html", h.page(r, cd.Heading, "compose", cd))
}

// startFrom fills the form from the message a reply, forward or draft edit
// refers to. Who a reply goes to, its subject, its threading headers and
// the quoted text all come from the mail library, which is where the rules
// for them live (Reply-To, reply all without oneself, References).
func (h *Handlers) startFrom(ctx context.Context, acct *session.AccountSession, cd *composeData, folder, uidParam string) error {
	uid, ok := parseUID(uidParam)
	if !ok {
		return errors.New("no such message")
	}
	client, err := h.imapClient(ctx, acct)
	if err != nil {
		return err
	}
	defer client.Close()

	// A draft is edited in the Drafts folder and nowhere else. Saving or
	// sending replaces what was opened, so a link that could open any
	// message "as a draft" would be a link that erases it.
	if cd.Mode == modeDraft {
		if folder, err = client.DraftsFolder(ctx); err != nil {
			return err
		}
	}

	// Peek: answering a message from the reader has already marked it
	// read, and opening a draft should not.
	msg, err := fetchMessage(ctx, client, folder, uid, true)
	if err != nil {
		return err
	}
	account := h.accountConfig(acct)

	switch cd.Mode {
	case modeReply, modeReplyAll:
		opts := maillib.BuildReply(account, msg, "", cd.Mode == modeReplyAll, true)
		cd.To, cd.Cc = formatAddressList(opts.To), formatAddressList(opts.Cc)
		cd.Subject, cd.Body = opts.Subject, "\n"+opts.TextBody
		cd.InReplyTo, cd.References = opts.InReplyTo, strings.Join(opts.References, " ")

	case modeForward:
		opts := maillib.BuildForward(account, msg, nil, "")
		cd.Subject, cd.Body = opts.Subject, "\n"+opts.TextBody
		cd.AttFolder, cd.AttUID, cd.Attachments = folder, uid, carried(msg.Attachments)

	case modeDraft:
		cd.To, cd.Cc, cd.Bcc = formatAddressList(msg.To), formatAddressList(msg.Cc), formatAddressList(msg.Bcc)
		cd.Subject, cd.Body = msg.Subject, msg.TextBody
		if msg.HTMLBody != "" {
			var dropped bool
			if cd.HTML, dropped = sanitize.Draft(msg.HTMLBody); dropped {
				cd.Info = "This draft has pictures in its text that cannot be shown here. Saving or sending from this page takes them out of the text. Any that are attached to the draft stay attached."
			}
		}
		cd.InReplyTo, cd.References = msg.InReplyTo, strings.Join(msg.References, " ")
		cd.DraftUID = uid
		cd.AttFolder, cd.AttUID, cd.Attachments = folder, uid, carried(msg.Attachments)
	}
	return nil
}

// composeError is a mistake in the form, with the field it is in when
// there is one.
type composeError struct {
	Field string
	Msg   string
}

func (e *composeError) Error() string { return e.Msg }

// composeResult is the answer to Send and Save draft, read by compose.js.
type composeResult struct {
	OK       bool     `json:"ok"`
	Error    string   `json:"error,omitempty"`
	Field    string   `json:"field,omitempty"`
	Redirect string   `json:"redirect,omitempty"`
	Notice   string   `json:"notice,omitempty"`
	Warnings []string `json:"warnings,omitempty"`

	// After Save draft: where the draft now is, and what it carries.
	DraftFolder string              `json:"draft_folder,omitempty"`
	DraftUID    uint32              `json:"draft_uid,omitempty"`
	Attachments []carriedAttachment `json:"attachments"`
}

func composeFail(w http.ResponseWriter, status int, err error) {
	res := composeResult{Error: err.Error()}
	var ce *composeError
	if errors.As(err, &ce) {
		res.Field = ce.Field
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(res)
}

// readComposeForm takes in a Compose request: it lifts the limits that are
// sized for ordinary pages, and turns "too large" into words.
func readComposeForm(w http.ResponseWriter, r *http.Request) error {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(composeDeadline)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)

	// The server has already capped the body at MaxComposeBytes.
	err := r.ParseMultipartForm(8 << 20)
	if errors.Is(err, http.ErrNotMultipart) {
		err = r.ParseForm()
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errTooLarge
	}
	if err != nil {
		return errors.New("The form could not be read. Please try again.")
	}
	return nil
}

var errTooLarge = &composeError{Field: "attachments", Msg: "That is too much to send in one message. Attachments can add up to " + sizeLabel(maxAttachmentBytes) + "."}

// buildMessage turns the Compose form into the message to save or send.
// Send and Save draft both go through here, so a draft holds exactly what
// sending it would send: Bcc and attachments included.
func (h *Handlers) buildMessage(ctx context.Context, r *http.Request, acct *session.AccountSession, client *maillib.IMAPClient) (maillib.SendOptions, error) {
	opts := maillib.SendOptions{
		From:    maillib.Address{Name: h.displayName(acct), Address: acct.Email},
		Subject: oneLine(r.FormValue("subject")),
	}

	for _, f := range []struct {
		field string
		dst   *[]maillib.Address
	}{{"to", &opts.To}, {"cc", &opts.Cc}, {"bcc", &opts.Bcc}} {
		list, err := parseAddressList(r.FormValue(f.field))
		if err != nil {
			return opts, &composeError{Field: f.field, Msg: capitalise(err.Error())}
		}
		*f.dst = list
	}

	opts.TextBody = r.FormValue("text_body")
	if html := strings.TrimSpace(r.FormValue("html_body")); html != "" && html != "<p></p>" {
		opts.HTMLBody = html
	}

	opts.InReplyTo = messageIDs(r.FormValue("in_reply_to"), 1)
	if refs := messageIDs(r.FormValue("references"), 50); refs != "" {
		opts.References = strings.Fields(refs)
	}

	var total int64

	// Attachments the message started with, by position in the message
	// they are in.
	if keep := r.Form["att_keep"]; len(keep) > 0 {
		uid, ok := parseUID(r.FormValue("att_uid"))
		folder := r.FormValue("att_folder")
		if !ok || folder == "" {
			return opts, &composeError{Field: "attachments", Msg: "The attachments to carry over could not be found."}
		}
		src, err := fetchMessage(ctx, client, folder, uid, true)
		if err != nil {
			h.logger.Error("compose: fetching carried attachments", "err", err)
			if text := tooLarge(err); text != "" {
				return opts, &composeError{Field: "attachments", Msg: text + " Remove the attachments carried over from it, or attach the files again."}
			}
			return opts, &composeError{Field: "attachments", Msg: "The message these attachments come from is no longer there. Remove them, or attach the files again."}
		}
		seen := map[int]bool{}
		for _, k := range keep {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(src.Attachments) || seen[i] {
				return opts, &composeError{Field: "attachments", Msg: "The attachments have changed. Reload the page and try again."}
			}
			seen[i] = true
			a := src.Attachments[i]
			a.Filename = attachmentName(a, i)
			total += int64(len(a.Data))
			opts.Attachments = append(opts.Attachments, a)
		}
	}

	// Files picked or dropped in the form.
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["attachments"] {
			if total += fh.Size; total > maxAttachmentBytes {
				return opts, errTooLarge
			}
			f, err := fh.Open()
			if err != nil {
				return opts, &composeError{Field: "attachments", Msg: "The file " + fh.Filename + " could not be read."}
			}
			data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes+1))
			f.Close()
			if err != nil || int64(len(data)) != fh.Size {
				return opts, &composeError{Field: "attachments", Msg: "The file " + fh.Filename + " did not arrive whole. Please attach it again."}
			}
			ctype := fh.Header.Get("Content-Type")
			if ctype == "" {
				ctype = "application/octet-stream"
			}
			opts.Attachments = append(opts.Attachments, maillib.Attachment{
				Filename: fh.Filename, ContentType: ctype, Size: int64(len(data)), Data: data,
			})
		}
	}
	if total > maxAttachmentBytes {
		return opts, errTooLarge
	}
	return opts, nil
}

// ComposeSend sends the message in the form. A failure says why and leaves
// the form as it was; nothing is lost by trying again.
func (h *Handlers) ComposeSend(w http.ResponseWriter, r *http.Request) {
	if err := readComposeForm(w, r); err != nil {
		status := http.StatusBadRequest
		if err == errTooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		composeFail(w, status, err)
		return
	}
	ctx := r.Context()
	sess := sessionFromContext(ctx)
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(ctx, acct)
	if err != nil {
		composeFail(w, http.StatusServiceUnavailable, errors.New("Could not connect to the mail server. Nothing was sent."))
		return
	}
	defer func() { client.Close() }()

	// The draft this was opened from, if any, is removed once the message
	// is out. Where drafts are kept is asked now, while the connection is
	// known to be good, and of the server, never of the form.
	draftUID, fromDraft := parseUID(r.FormValue("draft_uid"))
	var draftsFolder string
	if fromDraft {
		if draftsFolder, err = client.DraftsFolder(ctx); err != nil {
			h.logger.Error("send: finding the Drafts folder", "err", err)
			composeFail(w, http.StatusBadGateway, errors.New("The mail server could not be asked about your drafts. Nothing was sent. Please try again."))
			return
		}
	}

	opts, err := h.buildMessage(ctx, r, acct, client)
	if err != nil {
		composeFail(w, http.StatusUnprocessableEntity, err)
		return
	}
	if len(opts.To)+len(opts.Cc)+len(opts.Bcc) == 0 {
		composeFail(w, http.StatusUnprocessableEntity, &composeError{Field: "to", Msg: "Add at least one recipient."})
		return
	}

	result, err := maillib.Send(ctx, h.accountConfig(acct), client, opts, true, h.logger)
	if err != nil {
		h.logger.Error("send failed", "recipients", len(opts.To)+len(opts.Cc)+len(opts.Bcc), "err", err)
		composeFail(w, http.StatusBadGateway, errors.New(sendFailure(err)))
		return
	}

	// From here on the message is out. Nothing below may read as "not
	// sent", or the person sends it twice.
	res := composeResult{OK: true, Redirect: "/inbox", Notice: "Message sent", Warnings: result.Warnings}

	if fromDraft {
		if client, err = h.deleteDraft(ctx, acct, client, draftsFolder, draftUID); err != nil {
			h.logger.Error("removing the draft that was sent", "err", err)
			res.Warnings = append(res.Warnings, "The message was sent, but its draft is still in Drafts.")
		}
	}
	writeJSON(w, res)
}

// ComposeDraft saves the form as a draft, in place of the version it was
// opened from or last saved as.
func (h *Handlers) ComposeDraft(w http.ResponseWriter, r *http.Request) {
	if err := readComposeForm(w, r); err != nil {
		status := http.StatusBadRequest
		if err == errTooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		composeFail(w, status, err)
		return
	}
	ctx := r.Context()
	sess := sessionFromContext(ctx)
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(ctx, acct)
	if err != nil {
		composeFail(w, http.StatusServiceUnavailable, errors.New("Could not connect to the mail server. The draft was not saved."))
		return
	}
	defer func() { client.Close() }()

	opts, err := h.buildMessage(ctx, r, acct, client)
	if err != nil {
		composeFail(w, http.StatusUnprocessableEntity, err)
		return
	}

	// Drafts live in the server's Drafts folder; the form names only the
	// number of the version it was opened from or last saved as.
	draftsFolder, err := client.DraftsFolder(ctx)
	if err != nil {
		h.logger.Error("save draft: finding the Drafts folder", "err", err)
		composeFail(w, http.StatusBadGateway, errors.New("The mail server could not be asked about your drafts, so the draft was not saved. Please try again."))
		return
	}
	oldUID, replacing := parseUID(r.FormValue("draft_uid"))

	// A draft that waits for approval keeps waiting when it is edited. If
	// that cannot be found out, nothing is saved: saving it unmarked would
	// quietly take it off the approvals list.
	var keywords []string
	if replacing {
		flags, err := client.FetchFlags(ctx, draftsFolder, oldUID)
		switch {
		case errors.Is(err, maillib.ErrNotFound):
			// The earlier version is gone (sent or removed elsewhere), so
			// this is saved as a draft of its own.
			replacing = false
		case err != nil:
			h.logger.Error("save draft: reading the earlier version", "err", err)
			composeFail(w, http.StatusBadGateway, errors.New("The earlier version of this draft could not be checked, so the draft was not saved. Please try again."))
			return
		case maillib.HasKeyword(flags, maillib.KeywordPendingApproval):
			keywords = append(keywords, maillib.KeywordPendingApproval)
		}
	}

	uid, err := maillib.SaveDraft(ctx, client, opts, keywords...)
	if errors.Is(err, maillib.ErrKeywordNotStored) {
		h.logger.Error("save draft: the approval mark was not kept", "leftover_uid", uid, "err", err)
		composeFail(w, http.StatusBadGateway, errors.New("The mail server did not keep this draft marked as waiting for approval, so the change was not saved. The earlier version is still in Drafts."))
		return
	}
	if err != nil {
		h.logger.Error("save draft failed", "err", err)
		composeFail(w, http.StatusBadGateway, errors.New("The draft could not be saved: "+plainReason(err)))
		return
	}

	res := composeResult{OK: true, Notice: "Draft saved", Attachments: carried(opts.Attachments)}
	if uid == 0 {
		// Saved, but the server did not say as what. The form keeps
		// pointing at the version it had, which is left alone, since
		// nothing can name its replacement.
		res.Warnings = append(res.Warnings, "The draft was saved, but the mail server did not say where. An earlier copy may still be in Drafts.")
		if replacing {
			res.DraftFolder, res.DraftUID = draftsFolder, oldUID
		}
		res.Attachments = nil
		writeJSON(w, res)
		return
	}
	res.DraftFolder, res.DraftUID = draftsFolder, uid

	if replacing && oldUID != uid {
		if client, err = h.deleteDraft(ctx, acct, client, draftsFolder, oldUID); err != nil {
			h.logger.Error("removing the earlier version of a draft", "err", err)
			res.Warnings = append(res.Warnings, "The draft was saved, but its earlier version is still in Drafts.")
		}
	}
	writeJSON(w, res)
}

// deleteDraft removes a draft that has been sent or replaced. The mail
// library drops the connection after some failures (a refused copy to Sent,
// for one), so a first failure is retried once on a new connection. It
// returns the client to go on with.
func (h *Handlers) deleteDraft(ctx context.Context, acct *session.AccountSession, client *maillib.IMAPClient, folder string, uid uint32) (*maillib.IMAPClient, error) {
	if folder == "" {
		return client, errors.New("no draft folder given")
	}
	err := client.DeleteMessage(ctx, folder, uid)
	if err == nil || errors.Is(err, maillib.ErrNotFound) || errors.Is(err, maillib.ErrUnsupported) {
		return client, err
	}
	fresh, cerr := h.imapClient(ctx, acct)
	if cerr != nil {
		return client, err
	}
	client.Close()
	return fresh, fresh.DeleteMessage(ctx, folder, uid)
}

// sendFailure says why a message did not go out, in the person's terms.
func sendFailure(err error) string {
	switch {
	case errors.Is(err, maillib.ErrSendRejected):
		// The server's own words, without the library's wrapping around
		// them.
		reason := strings.TrimSuffix(plainReason(err), ": "+maillib.ErrSendRejected.Error())
		reason = strings.TrimPrefix(reason, "SMTP send: ")
		return "The mail server refused the message (" + reason + "). Nothing was sent."
	case errors.Is(err, maillib.ErrDraftIncomplete):
		return "This draft could not be read in full, so it was not sent. It is still in Drafts."
	case errors.Is(err, maillib.ErrAuthFailed):
		return "The mail server did not accept your sign-in for sending. Nothing was sent. Signing out and in again may help."
	case errors.Is(err, maillib.ErrConnectionFailed):
		return "Could not reach the mail server to send. Nothing was sent. Please try again."
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "Sending took too long and was stopped. Check Sent before trying again."
	default:
		return "The message could not be sent: " + plainReason(err) + "."
	}
}

// plainReason is an error's text, trimmed to one modest line.
func plainReason(err error) string {
	s := oneLine(err.Error())
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return strings.TrimRight(s, ". ")
}

// oneLine keeps a value from carrying line breaks into a header.
func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return ' '
		}
		return r
	}, s))
}

// messageIDs keeps what looks like message identifiers from a form value,
// at most max of them, space-separated. The mail library holds them bare,
// "id@host", and adds the angle brackets itself.
func messageIDs(s string, max int) string {
	var out []string
	for _, f := range strings.Fields(oneLine(s)) {
		f = strings.TrimSuffix(strings.TrimPrefix(f, "<"), ">")
		if f == "" || len(f) > 998 || strings.ContainsAny(f, "<>\"(),;") {
			continue
		}
		if out = append(out, f); len(out) == max {
			break
		}
	}
	return strings.Join(out, " ")
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
