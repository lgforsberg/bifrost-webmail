package server

import (
	"encoding/json"
	stdhtml "html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// TestFolderRoles checks that the sidebar's fixed folders find Stalwart's
// names, and that a subfolder opens.
func TestFolderRoles(t *testing.T) {
	c := newTestWebmail(t)

	t.Run("sent opens Sent Items", func(t *testing.T) {
		body := c.get(t, "/sent", "")
		mustContain(t, body, `data-folder="Sent Items"`, `data-folder-role="sent"`, `<h2 class="inbox-title">Sent</h2>`)
		mustNotContain(t, body, "Could not load messages")
	})
	t.Run("trash and junk", func(t *testing.T) {
		mustContain(t, c.get(t, "/trash", ""), `data-folder="Deleted Items"`)
		mustContain(t, c.get(t, "/junk", ""), `data-folder="Junk Mail"`)
	})
	t.Run("a missing archive is empty, not an error", func(t *testing.T) {
		body := c.get(t, "/archive", "")
		mustContain(t, body, "No messages", `data-folder-role="archive"`)
		mustNotContain(t, body, "alert-error")
	})
	t.Run("subfolder with a slash", func(t *testing.T) {
		body := c.get(t, "/folder/Family%2FPhotos", "")
		mustContain(t, body, `data-folder="Family/Photos"`, "Family / Photos")
		mustNotContain(t, body, "alert-error")
	})
	t.Run("row links escape the folder", func(t *testing.T) {
		mustContain(t, c.get(t, "/folder/Family", ""), `href="/message/Family/1"`)
		c.move(t, url.Values{"folder": {"Family"}, "uids": {"1"}, "target": {"Family/Photos"}}, http.StatusOK)
		mustContain(t, c.get(t, "/folder/Family%2FPhotos", ""), `href="/message/Family%2FPhotos/1"`)
		mustContain(t, c.get(t, "/message/Family%2FPhotos/1", "reader-pane"), "The album is here")
	})
}

func TestSidebarFolders(t *testing.T) {
	c := newTestWebmail(t)
	c.post(t, "/folders/create", url.Values{"name": {`Odd "<b>" & name`}}, http.StatusOK)

	body := c.get(t, "/sidebar/folders", "folders")
	mustContain(t, body,
		`data-drop-folder="Family"`, `data-drop-folder="Family/Photos"`, `style="--depth: 1"`,
		`>Photos<`, `>Inbox / Receipts<`,
		`Odd &#34;&lt;b&gt;&#34; &amp; name`)
	// Folders with a fixed place in the sidebar are not repeated.
	mustNotContain(t, body, "Sent Items", "Deleted Items", "Junk Mail", `"Drafts"`, `<b>`)
}

// TestDeleteMovesToTrash: Delete is recoverable everywhere but in Trash, and
// in Trash nothing is erased unless the request says so.
func TestDeleteMovesToTrash(t *testing.T) {
	c := newTestWebmail(t)

	res := c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"3"}, "role": {"trash"}}, http.StatusOK)
	if res.Permanent || res.Folder != "Deleted Items" {
		t.Errorf("delete from the inbox: %+v, want a move to Deleted Items", res)
	}
	mustNotContain(t, c.get(t, "/inbox", ""), `data-uid="3"`)
	mustContain(t, c.get(t, "/trash", ""), "Message 3")

	// "permanent" on a message that is not in Trash still only moves it.
	res = c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"4"}, "role": {"trash"}, "permanent": {"1"}}, http.StatusOK)
	if res.Permanent || res.Folder != "Deleted Items" {
		t.Errorf("permanent delete from the inbox: %+v, want a move to Deleted Items", res)
	}
	mustContain(t, c.get(t, "/trash", ""), "Message 4")

	// The copies in Deleted Items have UIDs of their own there: 1 and 2.
	// Deleting again without saying "for good" erases nothing.
	c.move(t, url.Values{"folder": {"Deleted Items"}, "uids": {"1"}, "role": {"trash"}}, http.StatusConflict)
	mustContain(t, c.get(t, "/trash", ""), "Message 3", "Message 4")

	res = c.move(t, url.Values{"folder": {"Deleted Items"}, "uids": {"1"}, "role": {"trash"}, "permanent": {"1"}}, http.StatusOK)
	if !res.Permanent || len(res.Moved) != 1 {
		t.Errorf("permanent delete from Trash: %+v, want permanent", res)
	}
	trash := c.get(t, "/trash", "")
	mustNotContain(t, trash, "Message 3")
	mustContain(t, trash, "Message 4")
}

// A folder that merely looks like Trash is an ordinary folder: what is
// deleted from it goes to Trash, whatever the request claims.
func TestDeleteFromLookalikeFolder(t *testing.T) {
	c := newTestWebmail(t)
	c.post(t, "/folders/create", url.Values{"name": {"deleted items"}}, http.StatusOK)
	c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"9"}, "target": {"deleted items"}}, http.StatusOK)

	res := c.move(t, url.Values{"folder": {"deleted items"}, "uids": {"1"}, "role": {"trash"}, "permanent": {"1"}}, http.StatusOK)
	if res.Permanent || res.Folder != "Deleted Items" {
		t.Errorf("delete from a lookalike folder: %+v, want a move to Deleted Items", res)
	}
	mustContain(t, c.get(t, "/trash", ""), "Message 9")
}

// There is no message 0. Asked for by number it must be refused, not passed
// on to the server, where it can mean "the last message".
func TestMessageZeroIsRefused(t *testing.T) {
	c := newTestWebmail(t)
	for _, path := range []string{"/message/INBOX/0", "/attachment/INBOX/0/x.pdf"} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: %d, want 400", path, resp.StatusCode)
		}
	}
	c.post(t, "/message/INBOX/0/read", nil, http.StatusBadRequest)
	c.post(t, "/message/INBOX/0/unread", nil, http.StatusBadRequest)
	c.post(t, "/approvals/approve", url.Values{"uid": {"0"}}, http.StatusBadRequest)
	c.post(t, "/approvals/reject", url.Values{"uid": {"0"}, "folder": {"Drafts"}}, http.StatusBadRequest)
	c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"0"}, "role": {"trash"}}, http.StatusBadRequest)

	// The single-message routes that Move to… replaced are gone.
	for _, path := range []string{"/message/INBOX/5/delete", "/message/INBOX/5/archive", "/message/INBOX/5/move"} {
		c.post(t, path, url.Values{"target": {"Family"}}, http.StatusNotFound)
	}
	mustContain(t, c.get(t, "/inbox", ""), `data-uid="5"`)
}

// Rejecting a draft that waits for approval moves it to Trash.
func TestRejectMovesDraftToTrash(t *testing.T) {
	c := newTestWebmail(t)
	c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"11"}, "target": {"Drafts"}}, http.StatusOK)

	c.post(t, "/approvals/reject", url.Values{"uid": {"1"}, "folder": {"Drafts"}}, http.StatusOK)
	mustNotContain(t, c.get(t, "/drafts", ""), "Message 11")
	mustContain(t, c.get(t, "/trash", ""), "Message 11")
}

func TestMoveMessages(t *testing.T) {
	c := newTestWebmail(t)

	t.Run("several to a folder", func(t *testing.T) {
		res := c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"4,5,5"}, "target": {"Family/Photos"}}, http.StatusOK)
		if len(res.Moved) != 2 || res.Label != "Family / Photos" || res.Permanent {
			t.Errorf("got %+v", res)
		}
		photos := c.get(t, "/folder/Family%2FPhotos", "")
		mustContain(t, photos, "Message 4", "Message 5")
		mustNotContain(t, c.get(t, "/inbox", ""), `data-uid="4"`, `data-uid="5"`)
	})
	t.Run("archive creates Archive", func(t *testing.T) {
		res := c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"6"}, "role": {"archive"}}, http.StatusOK)
		if res.Folder != "Archive" || res.Label != "Archive" {
			t.Errorf("got %+v", res)
		}
		mustContain(t, c.get(t, "/archive", ""), "Message 6")
	})
	t.Run("junk by role", func(t *testing.T) {
		res := c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"7"}, "role": {"junk"}}, http.StatusOK)
		if res.Folder != "Junk Mail" || res.Label != "Junk" {
			t.Errorf("got %+v", res)
		}
	})
	t.Run("to the same folder is a no-op", func(t *testing.T) {
		res := c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"8"}, "role": {"inbox"}}, http.StatusOK)
		if len(res.Moved) != 0 {
			t.Errorf("got %+v", res)
		}
		mustContain(t, c.get(t, "/inbox", ""), `data-uid="8"`)
	})
	t.Run("refusals", func(t *testing.T) {
		c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"9"}, "target": {"Nowhere"}}, http.StatusNotFound)
		c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"x"}, "role": {"trash"}}, http.StatusBadRequest)
		c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"9"}, "role": {"drafts"}}, http.StatusBadRequest)
		c.move(t, url.Values{"folder": {"INBOX"}, "uids": {"9"}}, http.StatusBadRequest)
	})
	t.Run("needs the CSRF token", func(t *testing.T) {
		resp, err := c.client.PostForm(c.base+"/messages/move", url.Values{"folder": {"INBOX"}, "uids": {"9"}, "role": {"trash"}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("status %d, want 403", resp.StatusCode)
		}
	})
	t.Run("load more continues from an offset", func(t *testing.T) {
		// 51 seeded, 4 moved out above, so 47 are left and one page holds them.
		body := c.get(t, "/inbox", "")
		mustNotContain(t, body, `id="list-more"`)
		if n := strings.Count(body, `class="message-row`); n != 47 {
			t.Errorf("rows = %d, want 47", n)
		}
		more := c.get(t, "/inbox?offset=45", "list-more")
		if n := strings.Count(more, `class="message-row`); n != 2 {
			t.Errorf("rows after offset 45 = %d, want 2", n)
		}
	})
}

func TestReaderBody(t *testing.T) {
	c := newTestWebmail(t)

	plain := c.get(t, "/message/Family/1", "reader-pane")
	mustContain(t, plain,
		`<a href="https://example.com/album?id=1&amp;x=2" target="_blank" rel="noopener noreferrer">`,
		`2</a>). Bring &lt;cake&gt;!`)

	// Images from the web stay out until asked for.
	html := c.get(t, "/message/Family/2", "reader-pane")
	mustContain(t, html, `sandbox="allow-same-origin"`, "blocked:alert(1)",
		`class="images-hidden"`, `hx-get="/message/Family/2?images=1"`)
	mustNotContain(t, html, "allow-popups", "allow-scripts", "javascript:", "example.com/p.png", "p.png")

	// The frame itself may load nothing from the network.
	mustContain(t, stdhtml.UnescapeString(html),
		`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'none'; base-uri 'none'">`)

	shown := c.get(t, "/message/Family/2?images=1", "reader-pane")
	mustNotContain(t, shown, `class="images-hidden"`)
	// Shown images come through the proxy, under an address signed for
	// this session, and the frame may load from the proxy and nowhere else.
	m := regexp.MustCompile(`/proxy/image/[\w-]{22}\?url=https%3A%2F%2Fexample.com%2Fp.png`).FindString(shown)
	if m == "" {
		t.Fatalf("no signed proxy address in %s", shown)
	}
	host := strings.TrimPrefix(c.base, "http://")
	mustContain(t, stdhtml.UnescapeString(shown),
		"img-src data: http://"+host+"/proxy/image/ https://"+host+"/proxy/image/;")

	// An address nobody signed is not fetched: not the old unsigned form,
	// and not a signature made up or altered.
	for path, want := range map[string]int{
		"/proxy/image?url=https%3A%2F%2Fexample.com%2Fp.png":                        http.StatusNotFound,
		"/proxy/image/AAAAAAAAAAAAAAAAAAAAAA?url=https%3A%2F%2Fexample.com%2Fp.png": http.StatusForbidden,
		m + "%3Ftrack%3D1": http.StatusForbidden,
	} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s: %d, want %d", path, resp.StatusCode, want)
		}
	}

	// No note when there is nothing to hide.
	mustNotContain(t, plain, `class="images-hidden"`)
	// The message list never carries it, only the open message.
	mustNotContain(t, c.get(t, "/folder/Family", ""), "Show images")
}

// --- helpers ---------------------------------------------------------------

var csrfRe = regexp.MustCompile(`name="csrf-token" content="([0-9a-f]+)"`)

func (c *testWebmail) csrf(t *testing.T) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(c.get(t, "/settings", ""))
	if m == nil {
		t.Fatal("no CSRF token on the page")
	}
	return m[1]
}

func (c *testWebmail) post(t *testing.T, path string, form url.Values, want int) string {
	t.Helper()
	req, _ := http.NewRequest("POST", c.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", c.csrf(t))
	req.Header.Set("HX-Request", "true")
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("POST %s: status %d, want %d\n%s", path, resp.StatusCode, want, body)
	}
	return string(body)
}

type moveResponse struct {
	Moved     []uint32 `json:"moved"`
	Folder    string   `json:"folder"`
	Label     string   `json:"label"`
	Permanent bool     `json:"permanent"`
	Error     string   `json:"error"`
}

func (c *testWebmail) move(t *testing.T, form url.Values, want int) moveResponse {
	t.Helper()
	var res moveResponse
	body := c.post(t, "/messages/move", form, want)
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("move answer is not JSON: %v\n%s", err, body)
	}
	return res
}
