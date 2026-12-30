package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/lgforsberg/bifrost-webmail/internal/sanitize"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
	maillib "github.com/lgforsberg/bifrost/mail"
)

// maxApprovals is how many waiting drafts one page shows. Each is fetched
// whole, so that everything it would send is on screen.
const maxApprovals = 25

// approvalsData is what approvals.html shows.
type approvalsData struct {
	Folder string
	Drafts []pendingDraft
	More   bool
	// Notice reports what Approve or Reject just did; NoticeError says it
	// went wrong.
	Notice      string
	NoticeError bool
	Warnings    []string
	Error       string
}

// pendingDraft is a draft someone (an agent, usually) wrote and marked as
// waiting for a person to approve. Everything approving would send is
// here: who it claims to be from, every recipient, blind copies too, every
// attachment, and the message as its recipients will see it.
type pendingDraft struct {
	UID       uint32
	MessageID string
	Subject   string
	// From is the sender the draft names, which is also who it is sent as.
	// FromOther is set when that is not the address signed in with.
	From        string
	FromOther   bool
	To, Cc, Bcc string
	Date        string
	DateISO     string
	// Frame is the formatted version, ready for a sandboxed frame like the
	// one messages are read in; most mail programs show that version and
	// not the text. Text is the text version, shown when there is no
	// formatted one. TextCut says it was too long to show whole.
	Frame        string
	RemoteImages int
	Text         string
	TextCut      bool
	Attachments  []carriedAttachment
	// NoRecipients is set when the draft is addressed to nobody: it can be
	// edited or rejected, not sent.
	NoRecipients bool
	// Unreadable is set when the draft could not be loaded in full. Such a
	// draft can be opened or rejected, not approved unseen.
	Unreadable bool
}

// maxApprovalText is how much of a text-only draft a card shows.
const maxApprovalText = 20000

// Approvals lists the drafts that wait for approval.
func (h *Handlers) Approvals(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		data := &approvalsData{Error: "Could not connect to the mail server"}
		h.render(w, r, "approvals.html", h.page(r, "Pending approvals", "approvals", data))
		return
	}
	defer client.Close()

	data := h.pendingApprovals(r, client, acct)
	h.render(w, r, "approvals.html", h.page(r, "Pending approvals", "approvals", data))
}

func (h *Handlers) pendingApprovals(r *http.Request, client *maillib.IMAPClient, acct *session.AccountSession) *approvalsData {
	ctx := r.Context()
	data := &approvalsData{}

	folder, err := client.DraftsFolder(ctx)
	if err != nil {
		h.logger.Error("approvals: finding the Drafts folder", "err", err)
		data.Error = "The drafts waiting for approval could not be listed"
		return data
	}
	data.Folder = folder

	envelopes, err := client.Search(ctx, folder, maillib.SearchCriteria{
		Keywords: []string{maillib.KeywordPendingApproval},
		Limit:    maxApprovals + 1,
	})
	if err != nil {
		h.logger.Error("search approvals", "err", err)
		data.Error = "The drafts waiting for approval could not be listed"
		return data
	}
	if len(envelopes) > maxApprovals {
		envelopes, data.More = envelopes[:maxApprovals], true
	}

	for _, env := range envelopes {
		d := pendingDraft{
			UID: env.UID, Subject: env.Subject,
			To: formatAddressList(env.To), Cc: formatAddressList(env.Cc),
			Date: formatDate(env.Date), DateISO: isoTime(env.Date),
		}
		msg, err := fetchMessage(ctx, client, folder, env.UID, true)
		if err != nil || len(msg.Warnings) > 0 {
			if err != nil {
				h.logger.Error("loading a draft for approval", "uid", env.UID, "err", err)
			}
			d.Unreadable = true
		}
		if msg != nil {
			d.MessageID = msg.MessageID
			d.From = formatAddress(msg.From)
			d.FromOther = !strings.EqualFold(strings.TrimSpace(msg.From.Address), acct.Email)
			d.To, d.Cc, d.Bcc = formatAddressList(msg.To), formatAddressList(msg.Cc), formatAddressList(msg.Bcc)
			d.NoRecipients = len(msg.To)+len(msg.Cc)+len(msg.Bcc) == 0
			d.Attachments = carried(msg.Attachments)
			if msg.HTMLBody != "" {
				// The formatted version is what most recipients see, and it
				// need not say what the text version says. It is shown the
				// way a received message is: cleaned, in a frame that can
				// run nothing and load nothing.
				clean := sanitize.Message(msg.HTMLBody, sanitize.Options{Inline: inlinePictures(msg.Attachments)})
				d.RemoteImages = clean.Remote
				d.Frame = messageFrame(clean.HTML, r, false)
			} else if text := []rune(msg.TextBody); len(text) > maxApprovalText {
				d.Text, d.TextCut = string(text[:maxApprovalText]), true
			} else {
				d.Text = msg.TextBody
			}
		}
		data.Drafts = append(data.Drafts, d)
	}
	return data
}

// errNotPending means the draft is not, or no longer, the one that was
// shown waiting for approval.
var errNotPending = errors.New("This draft is no longer waiting for approval, or has changed since this page was loaded. Nothing was done with it.")

// checkPending makes sure an approval or rejection applies to the draft
// that was on screen: still there under the same number, still waiting, and
// still the same message. A draft that was edited is a different message in
// IMAP, with a different number, so this is what ties the click to what was
// read. It returns the draft.
func (h *Handlers) checkPending(ctx context.Context, client *maillib.IMAPClient, folder string, uid uint32, messageID string) (*maillib.Message, error) {
	msg, err := fetchMessage(ctx, client, folder, uid, true)
	if err != nil || msg.MessageID == "" || msg.MessageID != messageID || !maillib.HasKeyword(msg.Flags, maillib.KeywordPendingApproval) {
		return nil, errNotPending
	}
	return msg, nil
}

// ApproveMessage sends a draft that waits for approval.
func (h *Handlers) ApproveMessage(w http.ResponseWriter, r *http.Request) {
	h.decideApproval(w, r, func(ctx context.Context, client *maillib.IMAPClient, acct *session.AccountSession, folder string, msg *maillib.Message) (*approvalsData, *maillib.IMAPClient) {
		if len(msg.To)+len(msg.Cc)+len(msg.Bcc) == 0 {
			return &approvalsData{Notice: "This draft is addressed to nobody, so it was not sent. Use Edit to add a recipient.", NoticeError: true}, client
		}

		// Force, because this approval is the reason for sending. Folder,
		// so that what is sent is the draft that was just checked.
		result, err := maillib.SendDraftWithOptions(ctx, h.accountConfig(acct), client, msg.UID,
			maillib.SendDraftOptions{SaveToSent: true, Force: true, Folder: folder}, h.logger)
		if err != nil {
			h.logger.Error("approve: sending the draft", "err", err)
			return &approvalsData{Notice: sendFailure(err), NoticeError: true}, client
		}

		// The message is out. A draft that is still listed as waiting could
		// be approved, and so sent, a second time, so make sure it is gone.
		out := &approvalsData{Notice: "Approved and sent"}
		var gone bool
		if client, gone = h.removeSentDraft(ctx, acct, client, folder, msg.UID); !gone {
			out.Warnings = append(out.Warnings, "The message was sent, but its draft could not be removed and may still be listed below. Reject it; approving it again would send it twice.")
		}
		for _, warning := range result.Warnings {
			// Said above, in plainer words, or put right since.
			if !strings.Contains(warning, "the draft is still in") {
				out.Warnings = append(out.Warnings, capitalise(warning))
			}
		}
		return out, client
	})
}

// removeSentDraft makes sure a draft that has just been sent is no longer
// in Drafts waiting for approval. It reports whether that is so, and
// returns the connection to go on with.
func (h *Handlers) removeSentDraft(ctx context.Context, acct *session.AccountSession, client *maillib.IMAPClient, folder string, uid uint32) (*maillib.IMAPClient, bool) {
	// A send can leave its connection closed, so look on a new one.
	if fresh, err := h.imapClient(ctx, acct); err == nil {
		client.Close()
		client = fresh
	}
	if _, err := client.FetchFlags(ctx, folder, uid); errors.Is(err, maillib.ErrNotFound) {
		return client, true
	}
	client, err := h.deleteDraft(ctx, acct, client, folder, uid)
	if err == nil || errors.Is(err, maillib.ErrNotFound) {
		return client, true
	}
	h.logger.Error("approve: removing the sent draft", "err", err)
	// Still there. Taking the mark off at least takes it off this page.
	if err := client.RemoveKeyword(ctx, folder, []uint32{uid}, maillib.KeywordPendingApproval); err != nil {
		h.logger.Error("approve: unmarking the sent draft", "err", err)
	}
	return client, false
}

// RejectMessage moves a draft that waits for approval to Trash, where a
// rejection by mistake can be undone.
func (h *Handlers) RejectMessage(w http.ResponseWriter, r *http.Request) {
	h.decideApproval(w, r, func(ctx context.Context, client *maillib.IMAPClient, _ *session.AccountSession, folder string, msg *maillib.Message) (*approvalsData, *maillib.IMAPClient) {
		// permanent is never set here: a draft that somehow sits in Trash
		// already is left where it is.
		if _, err := h.trashMessages(ctx, client, folder, []uint32{msg.UID}, false); err != nil && !errors.Is(err, errAlreadyInTrash) {
			h.logger.Error("reject: moving the draft to Trash", "err", err)
			return &approvalsData{Notice: "The draft could not be moved to Trash", NoticeError: true}, client
		}
		return &approvalsData{Notice: "Rejected and moved to Trash"}, client
	})
}

// decideApproval is the common part of Approve and Reject: find the draft
// that was shown, make sure it is still that draft, act, and show the list
// again with what happened.
func (h *Handlers) decideApproval(w http.ResponseWriter, r *http.Request,
	act func(ctx context.Context, client *maillib.IMAPClient, acct *session.AccountSession, folder string, msg *maillib.Message) (*approvalsData, *maillib.IMAPClient)) {

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	uid, ok := parseUID(r.FormValue("uid"))
	if !ok {
		http.Error(w, "invalid uid", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	sess := sessionFromContext(ctx)
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(ctx, acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer func() { client.Close() }()

	// The Drafts folder is the server's, not the form's: approval acts on
	// drafts and nothing else.
	var outcome *approvalsData
	folder, err := client.DraftsFolder(ctx)
	if err != nil {
		h.logger.Error("approvals: finding the Drafts folder", "err", err)
		outcome = &approvalsData{Notice: "The mail server could not be asked about your drafts. Nothing was done. Please try again.", NoticeError: true}
	} else if msg, err := h.checkPending(ctx, client, folder, uid, r.FormValue("message_id")); err != nil {
		outcome = &approvalsData{Notice: err.Error(), NoticeError: true}
	} else {
		msg.UID = uid
		outcome, client = act(ctx, client, acct, folder, msg)
	}

	// The list again, on a connection known to be good: a send can leave
	// the one it used closed.
	if fresh, err := h.imapClient(ctx, acct); err == nil {
		client.Close()
		client = fresh
	}
	data := h.pendingApprovals(r, client, acct)
	data.Notice, data.NoticeError, data.Warnings = outcome.Notice, outcome.NoticeError, outcome.Warnings

	if outcome.NoticeError {
		// Still a page the browser shows; htmx swaps a 200.
		w.Header().Set("X-Approval", "failed")
	}
	h.render(w, r, "approvals.html", h.page(r, "Pending approvals", "approvals", data))
}
