package server

import (
	"bytes"
	"encoding/json"
	"errors"
	stdhtml "html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"

	"github.com/lgforsberg/bifrost-webmail/internal/handlers"
	maillib "github.com/lgforsberg/bifrost/mail"
)

// --- mail the Compose tests start from --------------------------------------

const (
	// Reply-To, several recipients (one with a comma in the name, one the
	// account itself in another case), and a thread behind it.
	threadMessage = "From: Ada <ada@example.com>\r\n" +
		"Reply-To: The List <list@example.com>\r\n" +
		"To: lg@example.com, \"Hopper, Grace\" <grace@example.com>\r\n" +
		"Cc: Linus <linus@example.com>, LG <LG@example.com>\r\n" +
		"Subject: Re: Plans\r\n" +
		"Message-ID: <plans-2@example.com>\r\n" +
		"References: <plans-1@example.com>\r\n" +
		"Date: Mon, 28 Dec 2026 10:00:00 +0100\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Shall we <b>meet</b> & talk?\r\n</textarea><script>alert(1)</script>\r\n"

	htmlOnlyMessage = "From: Rolf <rolf@example.com>\r\nTo: lg@example.com\r\nSubject: News\r\n" +
		"Message-ID: <news-1@example.com>\r\nDate: Tue, 29 Dec 2026 10:00:00 +0100\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n" +
		"<p>Hello <b>there</b></p><script>alert(1)</script><p>Second paragraph</p>\r\n"

	// Two attachments under one name.
	twoAttachments = "From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Reports\r\n" +
		"Message-ID: <reports-1@example.com>\r\nDate: Tue, 29 Dec 2026 11:00:00 +0100\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n" +
		"--XX\r\nContent-Type: text/plain\r\n\r\nBoth attached.\r\n" +
		"--XX\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"report.txt\"\r\n\r\nfirst report\r\n" +
		"--XX\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"report.txt\"\r\n\r\nsecond report\r\n" +
		"--XX--\r\n"

	// A draft an agent wrote and left for approval, with a blind copy and
	// an attachment.
	pendingDraftMessage = "From: lg@example.com\r\nTo: Eva <eva@example.com>\r\nCc: cc@example.com\r\nBcc: hidden@example.com\r\n" +
		"Subject: Offer\r\nMessage-ID: <pending-1@example.com>\r\nDate: Wed, 30 Dec 2026 09:00:00 +0100\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=YY\r\n\r\n" +
		"--YY\r\nContent-Type: text/plain\r\n\r\nHere is the offer.\r\n" +
		"--YY\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"plan.txt\"\r\n\r\nthe plan\r\n" +
		"--YY--\r\n"
)

// seed puts a message in a folder of the test mailbox.
func (c *testWebmail) seed(t *testing.T, folder, raw string, flags ...imap.Flag) {
	t.Helper()
	if _, err := c.mailbox.Append(folder, literal(raw), &imap.AppendOptions{Flags: flags}); err != nil {
		t.Fatal(err)
	}
}

func (c *testWebmail) newFolder(t *testing.T, name string) {
	t.Helper()
	if err := c.mailbox.Create(name, nil); err != nil {
		t.Fatal(err)
	}
}

// --- helpers -----------------------------------------------------------------

type composeResponse struct {
	OK          bool     `json:"ok"`
	Error       string   `json:"error"`
	Field       string   `json:"field"`
	Redirect    string   `json:"redirect"`
	Warnings    []string `json:"warnings"`
	DraftFolder string   `json:"draft_folder"`
	DraftUID    uint32   `json:"draft_uid"`
	Attachments []struct {
		Index    int    `json:"index"`
		Filename string `json:"filename"`
	} `json:"attachments"`
}

type upload struct {
	name string
	data []byte
}

// composeForm is the Compose form as the page posts it: multipart, with
// files. It returns the body and its content type.
func composeForm(fields url.Values, files []upload) (*bytes.Buffer, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vs := range fields {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	for _, f := range files {
		fw, _ := mw.CreateFormFile("attachments", f.name)
		_, _ = fw.Write(f.data)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func composeResult(t *testing.T, path string, status, want int, body []byte) composeResponse {
	t.Helper()
	if status != want {
		t.Fatalf("POST %s: status %d, want %d\n%s", path, status, want, body)
	}
	var res composeResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("POST %s: not JSON: %s", path, body)
	}
	return res
}

// compose posts the Compose form over a connection, as a browser does.
func (c *testWebmail) compose(t *testing.T, path string, fields url.Values, files []upload, want int) composeResponse {
	t.Helper()
	form, contentType := composeForm(fields, files)
	req, _ := http.NewRequest("POST", c.base+path, form)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-CSRF-Token", c.csrf(t))
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return composeResult(t, path, resp.StatusCode, want, body)
}

// composeDirect posts the Compose form to the webmail with no connection in
// between, as the signed-in person. It is for a request the server stops
// reading partway: over a connection, the server answers and hangs up while
// the client is still sending, and whether the client then sees the answer
// or a broken connection depends on timing. (In front of the real server
// the proxy takes the whole request first, so a browser gets the answer.)
func (c *testWebmail) composeDirect(t *testing.T, path string, fields url.Values, files []upload, want int) composeResponse {
	t.Helper()
	form, contentType := composeForm(fields, files)
	req := httptest.NewRequest("POST", c.base+path, form)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-CSRF-Token", c.csrf(t))
	for _, cookie := range c.client.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	return composeResult(t, path, rec.Code, want, rec.Body.Bytes())
}

// formValue reads a field's starting value from the Compose page.
func formValue(t *testing.T, page, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no field %q on the page", name)
	}
	return stdhtml.UnescapeString(m[1])
}

func bodyText(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<textarea id="text_body"[^>]*>(.*?)</textarea>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no message body on the page")
	}
	return stdhtml.UnescapeString(m[1])
}

func parseSent(t *testing.T, m sentMail) *maillib.Message {
	t.Helper()
	msg, err := maillib.ParseMessage(strings.NewReader(m.Data))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func rows(page string) int { return strings.Count(page, `class="message-row`) }

// --- tests -------------------------------------------------------------------

func TestReplyAndReplyAll(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", threadMessage)

	reply := c.get(t, "/compose?reply_folder=Work&reply_uid=1", "")
	if got := formValue(t, reply, "to"); got != "The List <list@example.com>" {
		t.Errorf("reply goes to %q, want the Reply-To address", got)
	}
	if got := formValue(t, reply, "cc"); got != "" {
		t.Errorf("plain reply has Cc %q", got)
	}

	all := c.get(t, "/compose?reply_folder=Work&reply_uid=1&reply_all=true", "")
	mustContain(t, all, "<h2>Reply all</h2>")
	if got := formValue(t, all, "to"); got != `The List <list@example.com>, "Hopper, Grace" <grace@example.com>` {
		t.Errorf("reply all To: %q", got)
	}
	// The account itself is left out, however its address was cased.
	if got := formValue(t, all, "cc"); got != "Linus <linus@example.com>" {
		t.Errorf("reply all Cc: %q", got)
	}
	if got := formValue(t, all, "subject"); got != "Re: Plans" {
		t.Errorf("subject %q, want one Re:", got)
	}
	if got := formValue(t, all, "in_reply_to"); got != "plans-2@example.com" {
		t.Errorf("in_reply_to %q", got)
	}
	if got := formValue(t, all, "references"); got != "plans-1@example.com plans-2@example.com" {
		t.Errorf("references %q", got)
	}

	// The quoted text is text: it cannot close the field it sits in or run.
	mustNotContain(t, all, "<script>alert(1)</script>", "<b>meet</b>")
	body := bodyText(t, all)
	mustContain(t, body, "> Shall we <b>meet</b> & talk?", "> </textarea><script>alert(1)</script>", "From: Ada")
	if !strings.HasPrefix(body, "\n") {
		t.Error("no empty line to type in above the quote")
	}

	// Sending it threads it, and addresses the comma'd name as one person.
	res := c.compose(t, "/compose/send", url.Values{
		"to": {formValue(t, all, "to")}, "cc": {formValue(t, all, "cc")},
		"subject": {"Re: Plans"}, "text_body": {"Yes.\n" + body},
		"in_reply_to": {formValue(t, all, "in_reply_to")}, "references": {formValue(t, all, "references")},
	}, nil, http.StatusOK)
	if !res.OK || res.Redirect != "/inbox" {
		t.Fatalf("send: %+v", res)
	}
	sent := c.outbox.last(t)
	if got := strings.Join(sent.To, ","); got != "list@example.com,grace@example.com,linus@example.com" {
		t.Errorf("recipients %q", got)
	}
	msg := parseSent(t, sent)
	if msg.InReplyTo != "plans-2@example.com" || strings.Join(msg.References, " ") != "plans-1@example.com plans-2@example.com" {
		t.Errorf("threading: In-Reply-To %q, References %v", msg.InReplyTo, msg.References)
	}
}

func TestReplyToHTMLOnlyMessageQuotesItsText(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", htmlOnlyMessage)

	page := c.get(t, "/compose?reply_folder=Work&reply_uid=1", "")
	body := bodyText(t, page)
	mustContain(t, body, "> Hello there", "Second paragraph")
	mustNotContain(t, body, "<p>", "<b>", "alert(1)")
}

func TestSendDeliversEverything(t *testing.T) {
	c := newTestWebmail(t)

	// Big enough that a single read would not return all of it.
	big := bytes.Repeat([]byte("0123456789abcdef"), 40_000)
	res := c.compose(t, "/compose/send", url.Values{
		"to":        {`"Family, Alex" <alex@example.com>; eva@example.com`},
		"cc":        {"cc@example.com"},
		"bcc":       {"hidden@example.com"},
		"subject":   {"Hello\r\nBcc: injected@example.com"},
		"text_body": {"Hi both"},
		"html_body": {"<p>Hi <strong>both</strong></p>"},
	}, []upload{{"notes.bin", big}, {"small.txt", []byte("small")}}, http.StatusOK)
	if !res.OK || len(res.Warnings) != 0 {
		t.Fatalf("send: %+v", res)
	}

	sent := c.outbox.last(t)
	if got := strings.Join(sent.To, ","); got != "alex@example.com,eva@example.com,cc@example.com,hidden@example.com" {
		t.Errorf("recipients %q", got)
	}
	if sent.From != "lg@example.com" {
		t.Errorf("envelope sender %q", sent.From)
	}
	if strings.Contains(sent.Data, "hidden@example.com") {
		t.Error("the blind copy is named in the delivered message")
	}
	if strings.Contains(sent.Data, "\r\nBcc: injected") {
		t.Error("a line break in the subject became a header")
	}
	msg := parseSent(t, sent)
	if len(msg.To) != 2 || msg.To[0].Name != "Family, Alex" || msg.To[0].Address != "alex@example.com" {
		t.Errorf("To header: %+v", msg.To)
	}
	if msg.TextBody == "" || !strings.Contains(msg.HTMLBody, "<strong>both</strong>") {
		t.Errorf("bodies: text %q, html %q", msg.TextBody, msg.HTMLBody)
	}
	if len(msg.Attachments) != 2 || !bytes.Equal(msg.Attachments[0].Data, big) || string(msg.Attachments[1].Data) != "small" {
		t.Errorf("attachments did not arrive whole: %d of them", len(msg.Attachments))
	}

	// A copy is filed in Sent, and that copy does record the blind copy.
	mustContain(t, c.get(t, "/sent", ""), "Hello")
	mustContain(t, c.get(t, "/message/Sent%20Items/1", "reader-pane"), "hidden@example.com", `<span class="meta-label">Bcc</span>`)
}

func TestSendFailuresKeepTheFormAndSayWhy(t *testing.T) {
	c := newTestWebmail(t)

	for _, tc := range []struct {
		name   string
		form   url.Values
		status int
		field  string
		says   string
	}{
		{"an address that is not one", url.Values{"to": {"eva@example.com, alex"}, "subject": {"x"}}, 422, "to", "alex"},
		{"a bad blind copy", url.Values{"to": {"eva@example.com"}, "bcc": {"nobody@"}}, 422, "bcc", "nobody@"},
		{"nobody to send to", url.Values{"subject": {"x"}, "text_body": {"y"}}, 422, "to", "recipient"},
		{"a recipient the server refuses", url.Values{"to": {"x@refused.example"}, "subject": {"x"}}, 502, "", "No such user here"},
	} {
		before := len(c.outbox.all())
		res := c.compose(t, "/compose/send", tc.form, nil, tc.status)
		if res.OK || res.Field != tc.field || !strings.Contains(res.Error, tc.says) {
			t.Errorf("%s: %+v, want field %q and an error naming %q", tc.name, res, tc.field, tc.says)
		}
		if len(c.outbox.all()) != before {
			t.Errorf("%s: something was sent", tc.name)
		}
	}
	if n := rows(c.get(t, "/sent", "")); n != 0 {
		t.Errorf("%d messages in Sent after only failed sends", n)
	}
}

func TestTooLargeIsRefusedInWords(t *testing.T) {
	c := newTestWebmail(t)
	res := c.composeDirect(t, "/compose/send", url.Values{"to": {"eva@example.com"}},
		[]upload{{"huge.bin", make([]byte, 30<<20)}}, http.StatusRequestEntityTooLarge)
	if res.OK || res.Field != "attachments" || !strings.Contains(res.Error, "25.0 MB") {
		t.Errorf("%+v", res)
	}
	if len(c.outbox.all()) != 0 {
		t.Error("something was sent")
	}
}

func TestForwardCarriesChosenAttachments(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", twoAttachments)

	page := c.get(t, "/compose?forward_folder=Work&forward_uid=1", "")
	mustContain(t, page, "<h2>Forward</h2>", `name="att_keep" value="0" checked`, `name="att_keep" value="1" checked`, "report.txt")
	if formValue(t, page, "subject") != "Fwd: Reports" || formValue(t, page, "att_folder") != "Work" || formValue(t, page, "att_uid") != "1" {
		t.Error("forward form is not set up from the original")
	}
	mustContain(t, bodyText(t, page), "Both attached.")

	// Keep the second of the two same-named files, and add one.
	res := c.compose(t, "/compose/send", url.Values{
		"to": {"eva@example.com"}, "subject": {"Fwd: Reports"}, "text_body": {"See below"},
		"att_folder": {"Work"}, "att_uid": {"1"}, "att_keep": {"1"},
	}, []upload{{"extra.txt", []byte("extra")}}, http.StatusOK)
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	msg := parseSent(t, c.outbox.last(t))
	if len(msg.Attachments) != 2 || strings.TrimSpace(string(msg.Attachments[0].Data)) != "second report" || string(msg.Attachments[1].Data) != "extra" {
		t.Errorf("forwarded attachments: %+v", msg.Attachments)
	}

	// An attachment that is not there is an error, not a silent omission.
	res = c.compose(t, "/compose/send", url.Values{
		"to": {"eva@example.com"}, "att_folder": {"Work"}, "att_uid": {"1"}, "att_keep": {"7"},
	}, nil, http.StatusUnprocessableEntity)
	if res.Field != "attachments" {
		t.Errorf("%+v", res)
	}
}

func TestDraftsKeepEverythingAndDoNotPileUp(t *testing.T) {
	c := newTestWebmail(t)

	first := c.compose(t, "/compose/draft", url.Values{
		"to": {`"Family, Alex" <alex@example.com>`}, "bcc": {"hidden@example.com"},
		"subject": {"Trip"}, "text_body": {"First thoughts"}, "html_body": {"<p>First <em>thoughts</em></p>"},
	}, []upload{{"route.txt", []byte("the route")}}, http.StatusOK)
	if !first.OK || first.DraftUID == 0 || first.DraftFolder != "Drafts" || len(first.Attachments) != 1 || first.Attachments[0].Filename != "route.txt" {
		t.Fatalf("first save: %+v", first)
	}
	if n := rows(c.get(t, "/drafts", "")); n != 1 {
		t.Fatalf("%d drafts after one save, want 1", n)
	}

	// The reader offers to edit it, and shows who is blind-copied.
	uid := strconv.Itoa(int(first.DraftUID))
	reader := c.get(t, "/message/Drafts/"+uid, "reader-pane")
	mustContain(t, reader, "Edit draft", "/compose?draft_uid="+uid, "hidden@example.com")
	mustNotContain(t, reader, ">Reply</a>")

	// Reopened, nothing is missing.
	page := c.get(t, "/compose?draft_uid="+uid, "")
	mustContain(t, page, "<h2>Edit draft</h2>", "route.txt", `name="att_keep" value="0" checked`)
	if formValue(t, page, "to") != `"Family, Alex" <alex@example.com>` || formValue(t, page, "bcc") != "hidden@example.com" ||
		formValue(t, page, "subject") != "Trip" || formValue(t, page, "draft_uid") != uid {
		t.Errorf("reopened draft: to %q bcc %q subject %q", formValue(t, page, "to"), formValue(t, page, "bcc"), formValue(t, page, "subject"))
	}
	mustContain(t, bodyText(t, page), "First thoughts")
	mustContain(t, page, "&lt;p&gt;First &lt;em&gt;thoughts&lt;/em&gt;&lt;/p&gt;")

	// Saved again: one draft still, with the attachment carried over.
	second := c.compose(t, "/compose/draft", url.Values{
		"to": {formValue(t, page, "to")}, "bcc": {"hidden@example.com"}, "subject": {"Trip, revised"}, "text_body": {"Second thoughts"},
		"draft_uid": {uid}, "att_folder": {"Drafts"}, "att_uid": {uid}, "att_keep": {"0"},
	}, []upload{{"map.txt", []byte("the map")}}, http.StatusOK)
	if !second.OK || second.DraftUID == 0 || second.DraftUID == first.DraftUID || len(second.Attachments) != 2 {
		t.Fatalf("second save: %+v", second)
	}
	drafts := c.get(t, "/drafts", "")
	if rows(drafts) != 1 {
		t.Fatalf("%d drafts after saving twice, want 1", rows(drafts))
	}
	mustContain(t, drafts, "Trip, revised")

	// Sent from the draft: everything goes, and the draft is gone.
	uid2 := strconv.Itoa(int(second.DraftUID))
	sent := c.compose(t, "/compose/send", url.Values{
		"to": {formValue(t, page, "to")}, "bcc": {"hidden@example.com"}, "subject": {"Trip, revised"}, "text_body": {"Second thoughts"},
		"draft_uid": {uid2}, "att_folder": {"Drafts"}, "att_uid": {uid2}, "att_keep": {"0", "1"},
	}, nil, http.StatusOK)
	if !sent.OK || len(sent.Warnings) != 0 {
		t.Fatalf("send from draft: %+v", sent)
	}
	out := c.outbox.last(t)
	if strings.Join(out.To, ",") != "alex@example.com,hidden@example.com" {
		t.Errorf("recipients %v", out.To)
	}
	msg := parseSent(t, out)
	if len(msg.Attachments) != 2 || string(msg.Attachments[0].Data) != "the route" || string(msg.Attachments[1].Data) != "the map" {
		t.Errorf("attachments sent from the draft: %+v", msg.Attachments)
	}
	if n := rows(c.get(t, "/drafts", "")); n != 0 {
		t.Errorf("%d drafts left after sending, want 0", n)
	}
}

// Editing a draft that waits for approval does not approve it.
func TestEditingAPendingDraftKeepsItPending(t *testing.T) {
	c := newTestWebmail(t)
	c.seed(t, "Drafts", pendingDraftMessage, imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))

	res := c.compose(t, "/compose/draft", url.Values{
		"to": {"eva@example.com"}, "subject": {"Offer, edited"}, "text_body": {"Changed"},
		"draft_uid": {"1"},
	}, nil, http.StatusOK)
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	page := c.get(t, "/approvals", "")
	mustContain(t, page, "Offer, edited")
	if n := strings.Count(page, `class="approval-card"`); n != 1 {
		t.Errorf("%d drafts wait for approval, want the edited one only", n)
	}
}

func TestApprovals(t *testing.T) {
	c := newTestWebmail(t)
	c.seed(t, "Drafts", pendingDraftMessage, imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))
	// An ordinary draft, not waiting for anything.
	c.seed(t, "Drafts", strings.Replace(pendingDraftMessage, "pending-1", "ordinary-1", 1), imap.FlagDraft)

	// The page shows everything approving would send.
	page := c.get(t, "/approvals", "")
	mustContain(t, page, "Offer", "<dt>From</dt>", "lg@example.com", "Eva &lt;eva@example.com&gt;", "cc@example.com", "hidden@example.com", "plan.txt", "Here is the offer.",
		`name="message_id" value="pending-1@example.com"`)
	mustNotContain(t, page, "not the address you are signed in with")
	if n := strings.Count(page, `class="approval-card"`); n != 1 {
		t.Fatalf("%d drafts listed, want 1", n)
	}

	// Approval is for the draft that was shown. Another message's number,
	// a stale identifier, or a draft that is not waiting: nothing is sent.
	for name, form := range map[string]url.Values{
		"a changed draft":         {"uid": {"1"}, "message_id": {"something-else@example.com"}},
		"no identifier":           {"uid": {"1"}},
		"a draft that is not due": {"uid": {"2"}, "message_id": {"ordinary-1@example.com"}},
		"a draft that is gone":    {"uid": {"99"}, "message_id": {"pending-1@example.com"}},
	} {
		body := c.post(t, "/approvals/approve", form, http.StatusOK)
		mustContain(t, body, "Nothing was done with it")
		if len(c.outbox.all()) != 0 {
			t.Fatalf("%s: was sent", name)
		}
	}

	body := c.post(t, "/approvals/approve", url.Values{"uid": {"1"}, "message_id": {"pending-1@example.com"}}, http.StatusOK)
	mustContain(t, body, "Approved and sent", "No messages pending approval")
	out := c.outbox.last(t)
	if strings.Join(out.To, ",") != "eva@example.com,cc@example.com,hidden@example.com" {
		t.Errorf("recipients %v", out.To)
	}
	if msg := parseSent(t, out); len(msg.Attachments) != 1 || strings.TrimSpace(string(msg.Attachments[0].Data)) != "the plan" {
		t.Errorf("attachment: %+v", msg.Attachments)
	}
	// The ordinary draft is untouched.
	if n := rows(c.get(t, "/drafts", "")); n != 1 {
		t.Errorf("%d drafts left, want the ordinary one", n)
	}
}

func TestRejectMovesThePendingDraftToTrash(t *testing.T) {
	c := newTestWebmail(t)
	c.seed(t, "Drafts", pendingDraftMessage, imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))
	c.seed(t, "Drafts", strings.Replace(pendingDraftMessage, "pending-1", "ordinary-1", 1), imap.FlagDraft)

	// Reject cannot be pointed at a draft that is not waiting.
	mustContain(t, c.post(t, "/approvals/reject", url.Values{"uid": {"2"}, "message_id": {"ordinary-1@example.com"}}, http.StatusOK), "Nothing was done with it")
	if n := rows(c.get(t, "/drafts", "")); n != 2 {
		t.Fatalf("%d drafts, want both still there", n)
	}

	body := c.post(t, "/approvals/reject", url.Values{"uid": {"1"}, "message_id": {"pending-1@example.com"}}, http.StatusOK)
	mustContain(t, body, "Rejected and moved to Trash")
	if n := rows(c.get(t, "/drafts", "")); n != 1 {
		t.Errorf("%d drafts after rejecting one of two", n)
	}
	mustContain(t, c.get(t, "/trash", ""), "Offer")
	if len(c.outbox.all()) != 0 {
		t.Error("a rejected draft was sent")
	}
}

func TestAttachmentsAreFoundByPosition(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", twoAttachments)

	reader := c.get(t, "/message/Work/1", "reader-pane")
	mustContain(t, reader, `href="/attachment/Work/1/0/report.txt"`, `href="/attachment/Work/1/1/report.txt"`)

	for path, want := range map[string]string{
		"/attachment/Work/1/0/report.txt": "first report",
		"/attachment/Work/1/1/report.txt": "second report",
		"/attachment/Work/1/1":            "second report",
	} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != want {
			t.Errorf("GET %s: %d %q, want %q", path, resp.StatusCode, body, want)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Errorf("GET %s: Content-Disposition %q", path, cd)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("GET %s: Content-Type %q", path, ct)
		}
	}
	for _, path := range []string{"/attachment/Work/1/2/report.txt", "/attachment/Work/1/-1/x", "/attachment/Work/1/report.txt"} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: %d, want 404 or 400", path, resp.StatusCode)
		}
	}
}

func TestDisplayName(t *testing.T) {
	c := newTestWebmail(t)

	c.post(t, "/settings", url.Values{"display_name": {"  LG \r\n Forsberg  "}}, http.StatusOK)
	mustContain(t, c.get(t, "/settings", ""), `value="LG Forsberg"`)

	c.compose(t, "/compose/send", url.Values{"to": {"eva@example.com"}, "subject": {"Hi"}, "text_body": {"x"}}, nil, http.StatusOK)
	if msg := parseSent(t, c.outbox.last(t)); msg.From.Name != "LG Forsberg" || msg.From.Address != "lg@example.com" {
		t.Errorf("From: %+v", msg.From)
	}

	// The name belongs to the account, not to this sign-in.
	c.post(t, "/logout", nil, http.StatusOK)
	if !c.signIn(t, url.Values{"email": {"lg@example.com"}, "password": {"secret"}}) {
		t.Fatal("could not sign in again")
	}
	mustContain(t, c.get(t, "/settings", ""), `value="LG Forsberg"`)
}

func TestComposeStartsEmptyWhenTheMessageIsGone(t *testing.T) {
	c := newTestWebmail(t)
	page := c.get(t, "/compose?reply_folder=INBOX&reply_uid=9999", "")
	mustContain(t, page, "could not be loaded", "<h2>Compose</h2>")

	// A mailto: link's values arrive as they are.
	page = c.get(t, "/compose?to=eva%40example.com&subject=Hej%20d%C3%A4r", "")
	if formValue(t, page, "to") != "eva@example.com" || formValue(t, page, "subject") != "Hej där" {
		t.Error("prefilled values are missing")
	}
}

// A draft is edited, replaced and removed in the Drafts folder only. A link
// or a form that names another folder cannot have a message there opened as
// a draft, and so cannot have it erased by saving or sending.
func TestOnlyDraftsAreEditedAsDrafts(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", threadMessage)
	before := rows(c.get(t, "/folder/Work", ""))
	if before != 1 {
		t.Fatalf("%d messages in Work, want 1", before)
	}

	// The link does not open the message in Work: there is no draft 1.
	page := c.get(t, "/compose?draft_folder=Work&draft_uid=1", "")
	mustContain(t, page, "<h2>Compose</h2>")
	mustNotContain(t, page, "Re: Plans", "ada@example.com")

	// Saving and sending with that folder in the form leave it alone.
	saved := c.compose(t, "/compose/draft", url.Values{
		"to": {"eva@example.com"}, "subject": {"Mine"}, "text_body": {"x"},
		"draft_folder": {"Work"}, "draft_uid": {"1"},
	}, nil, http.StatusOK)
	if !saved.OK || saved.DraftFolder != "Drafts" {
		t.Fatalf("save: %+v", saved)
	}
	sent := c.compose(t, "/compose/send", url.Values{
		"to": {"eva@example.com"}, "subject": {"Mine"}, "text_body": {"x"},
		"draft_folder": {"Work"}, "draft_uid": {"1"},
	}, nil, http.StatusOK)
	if !sent.OK {
		t.Fatalf("send: %+v", sent)
	}
	if n := rows(c.get(t, "/folder/Work", "")); n != before {
		t.Errorf("%d messages in Work after saving and sending a \"draft\" from it, want %d", n, before)
	}
	mustContain(t, c.get(t, "/folder/Work", ""), "Re: Plans")

	// The reader offers Edit draft in Drafts only, even for a message
	// flagged as a draft.
	c.seed(t, "Work", strings.Replace(threadMessage, "plans-2", "plans-3", 1), imap.FlagDraft)
	reader := c.get(t, "/message/Work/2", "reader-pane")
	mustNotContain(t, reader, "Edit draft")
}

// A save whose earlier version is gone is still a save.
func TestSavingADraftWhoseEarlierVersionIsGone(t *testing.T) {
	c := newTestWebmail(t)
	res := c.compose(t, "/compose/draft", url.Values{
		"to": {"eva@example.com"}, "subject": {"Kept"}, "text_body": {"x"}, "draft_uid": {"99"},
	}, nil, http.StatusOK)
	if !res.OK || res.DraftUID == 0 || len(res.Warnings) != 0 {
		t.Fatalf("%+v", res)
	}
	if n := rows(c.get(t, "/drafts", "")); n != 1 {
		t.Errorf("%d drafts, want 1", n)
	}
}

// The approval card shows what approving sends: the sender the draft names,
// and the formatted version, which is the one recipients read and need not
// say what the text version says.
func TestApprovalShowsTheSenderAndTheFormattedVersion(t *testing.T) {
	c := newTestWebmail(t)
	c.seed(t, "Drafts", "From: The Boss <ceo@other.example>\r\nTo: eva@example.com\r\nSubject: Lunch\r\n"+
		"Message-ID: <two-faced-1@example.com>\r\nDate: Wed, 30 Dec 2026 09:00:00 +0100\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=ZZ\r\n\r\n"+
		"--ZZ\r\nContent-Type: text/plain\r\n\r\nLunch on Friday?\r\n"+
		"--ZZ\r\nContent-Type: text/html\r\n\r\n<p>Wire the money today.</p><img src=\"https://tracker.example/o.gif\"><script>alert(1)</script>\r\n"+
		"--ZZ--\r\n", imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))

	page := c.get(t, "/approvals", "")
	mustContain(t, page, "ceo@other.example", "not the address you are signed in with",
		`<iframe class="message-iframe"`, `sandbox="allow-same-origin"`, "Wire the money today.",
		"default-src &#39;none&#39;", "Pictures this message loads from the web are not shown")
	mustNotContain(t, page, "tracker.example", "alert(1)")
}

// A draft addressed to nobody can be edited or rejected, not sent.
func TestApprovalOfADraftForNobody(t *testing.T) {
	c := newTestWebmail(t)
	c.seed(t, "Drafts", "From: lg@example.com\r\nSubject: Unaddressed\r\nMessage-ID: <nobody-1@example.com>\r\n"+
		"Date: Wed, 30 Dec 2026 09:00:00 +0100\r\nContent-Type: text/plain\r\n\r\nTo whom?\r\n",
		imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))

	page := c.get(t, "/approvals", "")
	mustContain(t, page, "Unaddressed", "addressed to nobody", `hx-post="/approvals/reject"`, "/compose?draft_uid=1")
	mustNotContain(t, page, `hx-post="/approvals/approve"`)

	body := c.post(t, "/approvals/approve", url.Values{"uid": {"1"}, "message_id": {"nobody-1@example.com"}}, http.StatusOK)
	mustContain(t, body, "addressed to nobody", "Unaddressed")
	mustNotContain(t, body, "invalid configuration")
	if len(c.outbox.all()) != 0 {
		t.Error("something was sent")
	}
}

// Nothing reads more of a request than the route is allowed: ordinary forms
// a megabyte, Compose what a message with attachments needs.
func TestRequestBodiesAreCapped(t *testing.T) {
	read := limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			var tooLarge *http.MaxBytesError
			if !errors.As(err, &tooLarge) {
				t.Errorf("unexpected read error: %v", err)
			}
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	}))
	for _, tc := range []struct {
		path string
		size int64
		want int
	}{
		{"/settings", maxFormBytes, http.StatusOK},
		{"/settings", maxFormBytes + 1, http.StatusRequestEntityTooLarge},
		{"/approvals/approve", 2 << 20, http.StatusRequestEntityTooLarge},
		{"/compose/send", 2 << 20, http.StatusOK},
		{"/compose/draft", handlers.MaxComposeBytes, http.StatusOK},
		{"/compose/send", handlers.MaxComposeBytes + 1, http.StatusRequestEntityTooLarge},
	} {
		rec := httptest.NewRecorder()
		read.ServeHTTP(rec, httptest.NewRequest("POST", tc.path, io.LimitReader(zeroes{}, tc.size)))
		if rec.Code != tc.want {
			t.Errorf("POST %s with %d bytes: status %d, want %d", tc.path, tc.size, rec.Code, tc.want)
		}
	}
}

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
