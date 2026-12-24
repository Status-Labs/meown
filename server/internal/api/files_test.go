package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"meown/server/internal/store"
)

// raw sends a raw body (an upload) and decodes the JSON response into out.
func (c *client) raw(method, path string, body []byte, out any) int {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		decodeJSON(resp.Body, out)
	}
	return resp.StatusCode
}

// fetch GETs a URL without credentials, as an <img> tag would.
func fetch(t *testing.T, base, path string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func pngOf(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, 0, color.RGBA{255, 0, 0, 255})
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// rotatedJPEG is a w x h JPEG tagged with EXIF orientation 6 (rotate 90° clockwise), like phone photos.
func rotatedJPEG(w, h int) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil)
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xFF, 0xE1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}, seg...)
	data := b.Bytes()
	return append(append(append([]byte{}, data[:2]...), app1...), data[2:]...)
}

func decodeSize(t *testing.T, b []byte) (int, int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestAttachments(t *testing.T) {
	srv, st := newEnv(t)
	alice, bob, carol := signup(t, srv, "alice"), signup(t, srv, "bob"), signup(t, srv, "carol")
	var dm store.Conversation
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, &dm)
	files := "/conversations/" + itoa(dm.ID) + "/files"

	var photo, rotated, notes, fake store.Attachment
	if s := alice.raw("POST", files+"?name=photo.png", pngOf(2000, 1500), &photo); s != 201 {
		t.Fatalf("upload png: %d", s)
	}
	if photo.ContentType != "image/png" || *photo.Width != 2000 || photo.ThumbURL == nil {
		t.Fatalf("png upload: %+v", photo)
	}
	alice.raw("POST", files+"?name=IMG_0001.jpg", rotatedJPEG(40, 20), &rotated)
	if *rotated.Width != 20 || *rotated.Height != 40 || rotated.ThumbURL == nil {
		t.Fatalf("rotated jpeg should report upright size 20x40 with a preview: %+v", rotated)
	}
	alice.raw("POST", files+"?name=../../etc/notes.txt", []byte("hello\n"), &notes)
	if notes.Name != "notes.txt" || !strings.HasPrefix(notes.ContentType, "text/plain") || notes.ThumbURL != nil {
		t.Fatalf("text upload: %+v", notes)
	}
	alice.raw("POST", files+"?name=cat.png", []byte("<html><script>alert(1)</script>"), &fake)
	if fake.ContentType == "image/png" || fake.Width != nil {
		t.Fatalf("content type must be sniffed, not taken from the name: %+v", fake)
	}

	// Stored by date and conversation (docs/STORAGE.md).
	rec, err := st.File(context.Background(), photo.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := `/date=\d{4}-\d\d-\d\d/conversation_id=` + itoa(dm.ID) + `/[\w-]{24}\.`
	if !regexp.MustCompile(`^attachments`+dir+`png$`).MatchString(rec.BlobKey) || !regexp.MustCompile(`^thumbnails`+dir+`(png|jpg)$`).MatchString(*rec.ThumbKey) {
		t.Fatalf("storage keys: %s, %s", rec.BlobKey, *rec.ThumbKey)
	}

	// Permissions: outsiders can't upload; nobody can attach someone else's upload.
	if s := carol.raw("POST", files+"?name=x.txt", []byte("x"), nil); s != 404 {
		t.Fatalf("outsider upload: %d", s)
	}
	if s := bob.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{"attachment_ids": []int64{notes.ID}}, nil); s != 400 {
		t.Fatalf("attaching someone else's upload: %d", s)
	}
	if s := alice.raw("POST", files, nil, nil); s != 400 {
		t.Fatalf("empty upload: %d", s)
	}
	if s := alice.raw("POST", files+"?name=big.bin", make([]byte, 25<<20+1), nil); s != 413 {
		t.Fatalf("oversized upload: %d", s)
	}

	// A message with only attachments; bob gets it live.
	bobEvents := bob.events()
	var msg store.Message
	s := alice.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{
		"client_id": "m1", "attachment_ids": []int64{photo.ID, rotated.ID, notes.ID, fake.ID}}, &msg)
	if s != 201 || len(msg.Attachments) != 4 || msg.Attachments[0].URL == "" {
		t.Fatalf("send with attachments: %d %+v", s, msg)
	}
	expectEvent(t, bobEvents, "message.created")
	if s := alice.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{"attachment_ids": []int64{photo.ID}}, nil); s != 400 {
		t.Fatalf("re-attaching a sent file: %d", s)
	}
	// A retry with the same client_id returns the same message and attachments.
	var again store.Message
	alice.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{
		"client_id": "m1", "attachment_ids": []int64{photo.ID, rotated.ID, notes.ID, fake.ID}}, &again)
	if again.ID != msg.ID || len(again.Attachments) != 4 {
		t.Fatalf("retry: %+v", again)
	}

	var res struct{ Messages []store.Message }
	bob.do("GET", "/conversations/"+itoa(dm.ID)+"/messages", nil, &res)
	got := res.Messages[len(res.Messages)-1].Attachments
	if len(got) != 4 {
		t.Fatalf("bob sees %d attachments", len(got))
	}
	byName := map[string]store.Attachment{}
	for _, a := range got {
		byName[a.Name] = a
	}

	// Signed links work without a token, like an <img src>.
	resp, body := fetch(t, srv.URL, byName["photo.png"].URL)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || len(body) == 0 {
		t.Fatalf("download: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("images are shown inline: %q", resp.Header.Get("Content-Disposition"))
	}
	resp, body = fetch(t, srv.URL, *byName["photo.png"].ThumbURL)
	if w, h := decodeSize(t, body); resp.StatusCode != 200 || w != 800 || h != 600 {
		t.Fatalf("thumb: %d %dx%d", resp.StatusCode, w, h)
	}
	_, body = fetch(t, srv.URL, *byName["IMG_0001.jpg"].ThumbURL)
	if w, h := decodeSize(t, body); w != 20 || h != 40 {
		t.Fatalf("rotated thumb should be upright: %dx%d", w, h)
	}
	resp, _ = fetch(t, srv.URL, byName["cat.png"].URL)
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("non-images must download, sandboxed: %v", resp.Header)
	}

	// Tampered and expired links are refused.
	u, _ := url.Parse(byName["notes.txt"].URL)
	q := u.Query()
	q.Set("sig", "AAAA"+q.Get("sig")[4:])
	if resp, _ := fetch(t, srv.URL, u.Path+"?"+q.Encode()); resp.StatusCode != 403 {
		t.Fatalf("tampered link: %d", resp.StatusCode)
	}
	q = u.Query()
	q.Set("exp", "1000")
	if resp, _ := fetch(t, srv.URL, u.Path+"?"+q.Encode()); resp.StatusCode != 403 {
		t.Fatalf("expired link: %d", resp.StatusCode)
	}
	other := strings.Replace(u.Path, "/"+itoa(notes.ID)+"/", "/"+itoa(photo.ID)+"/", 1)
	if resp, _ := fetch(t, srv.URL, other+"?"+u.RawQuery); resp.StatusCode != 403 {
		t.Fatalf("a link must not open another file: %d", resp.StatusCode)
	}

	// Unsent uploads are cleaned up; sent ones stay.
	var stale store.Attachment
	alice.raw("POST", files+"?name=draft.txt", []byte("draft"), &stale)
	keys, err := st.DeleteStaleUploads(context.Background(), time.Now().Add(time.Minute))
	if err != nil || len(keys) != 1 {
		t.Fatalf("stale cleanup: %v %v", keys, err)
	}
	if resp, _ := fetch(t, srv.URL, byName["notes.txt"].URL); resp.StatusCode != 200 {
		t.Fatalf("sent file was removed: %d", resp.StatusCode)
	}
}

func TestProfileAndAvatar(t *testing.T) {
	srv := newServer(t)
	alice, bob := signup(t, srv, "alice"), signup(t, srv, "bob")
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, nil)
	bobEvents := bob.events()

	var me store.User
	if s := alice.raw("PUT", "/me/avatar", pngOf(300, 200), &me); s != 200 || me.Avatar == nil {
		t.Fatalf("set avatar: %d %+v", s, me)
	}
	expectEvent(t, bobEvents, "user.updated")
	resp, body := fetch(t, srv.URL, "/api/v1/avatars/"+*me.Avatar)
	if w, h := decodeSize(t, body); resp.StatusCode != 200 || w != 256 || h != 256 {
		t.Fatalf("avatar: %d %dx%d", resp.StatusCode, w, h)
	}
	first := *me.Avatar
	alice.raw("PUT", "/me/avatar", pngOf(64, 64), &me)
	if resp, _ := fetch(t, srv.URL, "/api/v1/avatars/"+first); resp.StatusCode != 404 {
		t.Fatalf("replaced avatar still served: %d", resp.StatusCode)
	}
	if s := alice.raw("PUT", "/me/avatar", []byte("not an image"), nil); s != 400 {
		t.Fatalf("bad avatar: %d", s)
	}

	if s := alice.do("PATCH", "/me", map[string]string{"display_name": "Alice A."}, &me); s != 200 || me.DisplayName != "Alice A." {
		t.Fatalf("rename: %d %+v", s, me)
	}
	if s := alice.do("PATCH", "/me", map[string]string{"display_name": "  "}, nil); s != 400 {
		t.Fatalf("blank name: %d", s)
	}
	var res struct{ Conversations []store.Conversation }
	bob.do("GET", "/conversations", nil, &res)
	for _, u := range res.Conversations[0].Members {
		if u.ID == alice.id && (u.DisplayName != "Alice A." || u.Avatar == nil) {
			t.Fatalf("bob sees stale profile: %+v", u)
		}
	}
	if s := alice.do("DELETE", "/me/avatar", nil, &me); s != 200 || me.Avatar != nil {
		t.Fatalf("clear avatar: %d %+v", s, me)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func decodeJSON(r io.Reader, out any) { json.NewDecoder(r).Decode(out) }
