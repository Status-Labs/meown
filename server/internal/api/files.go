package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"meown/server/internal/blob"
	"meown/server/internal/media"
	"meown/server/internal/store"
)

const (
	MaxUploadBytes = 25 << 20
	maxAvatarBytes = 10 << 20
	maxAttachments = 10
	// Download links are valid for 7-8 days and change once a day, so browsers can cache them.
	urlLifetime = 7 * 24 * time.Hour
)

// Where files are stored; docs/STORAGE.md describes the layout and how to query it. The folders
// hold only what never changes.
func uploadKey(kind string, conversationID int64, ext string) string {
	return fmt.Sprintf("%s/date=%s/conversation_id=%d/%s%s",
		kind, time.Now().UTC().Format(time.DateOnly), conversationID, newBlobID(), ext)
}

func avatarKey(id string) string { return "avatars/" + id + ".jpg" }

var extRE = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)

// fileExt is the name's extension if it's a plain one, else empty.
func fileExt(name string) string {
	if ext := strings.ToLower(path.Ext(name)); extRE.MatchString(ext) {
		return ext
	}
	return ""
}

func newBlobID() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---- signed URLs ----

func (a *API) sign(id int64, variant string, exp int64) string {
	m := hmac.New(sha256.New, a.secret)
	fmt.Fprintf(m, "file:%d:%s:%d", id, variant, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// fileURL is a relative, signed link to a file ("o", the original) or its thumbnail ("t"), or to
// the image of a message's link preview ("p", with the message's id).
func (a *API) fileURL(id int64, variant, name string) string {
	day := int64(24 * time.Hour / time.Second)
	exp := (time.Now().Unix()/day+1)*day + int64(urlLifetime/time.Second)
	return fmt.Sprintf("/api/v1/files/%d/%s/%s?exp=%d&sig=%s", id, variant, url.PathEscape(name), exp, a.sign(id, variant, exp))
}

func (a *API) signAttachment(at *store.Attachment) {
	at.URL = a.fileURL(at.ID, "o", at.Name)
	at.ThumbURL = nil
	if at.HasThumb {
		u := a.fileURL(at.ID, "t", at.Name)
		at.ThumbURL = &u
	}
}

// signMessage fills in attachment URLs. Every message the API sends goes through it.
func (a *API) signMessage(m *store.Message) {
	if m.Attachments == nil {
		m.Attachments = []store.Attachment{}
	}
	for i := range m.Attachments {
		a.signAttachment(&m.Attachments[i])
	}
	if m.Preview != nil && m.Preview.Width != nil {
		u := a.fileURL(m.ID, "p", "preview")
		m.Preview.ImageURL = &u
	}
}

func (a *API) signConversation(c *store.Conversation) {
	if c.LastMessage != nil {
		a.signMessage(c.LastMessage)
	}
}

// ---- upload / download ----

// cleanName keeps a display-safe base name.
func cleanName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	for utf8.RuneCountInString(name) > 200 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// upload stores the request body as a file in the conversation. The client then sends
// a message with attachment_ids to post it. Body: raw bytes; ?name= the file name.
func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxUploadBytes))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "files can be at most 25 MB")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "upload interrupted")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "empty_file", "the file is empty")
		return
	}
	name := cleanName(r.URL.Query().Get("name"))
	info := media.Inspect(data, name)
	f := store.File{
		Attachment:     store.Attachment{Name: name, ContentType: info.ContentType, Size: int64(len(data))},
		BlobKey:        uploadKey("attachments", id, fileExt(name)),
		UploaderID:     currentUser(r).ID,
		ConversationID: id,
	}
	if info.Image {
		f.Width, f.Height = &info.Width, &info.Height
		thumb, thumbType, err := media.Thumbnail(data, info)
		if err != nil {
			a.log.Warn("thumbnail failed", "name", name, "err", err)
		} else if thumb != nil {
			ext := ".jpg"
			if thumbType == "image/png" {
				ext = ".png"
			}
			k := uploadKey("thumbnails", id, ext)
			if err := a.blobs.Put(r.Context(), k, bytes.NewReader(thumb)); err != nil {
				a.internal(w, r, err)
				return
			}
			f.ThumbKey = &k
		}
	}
	if err := a.blobs.Put(r.Context(), f.BlobKey, bytes.NewReader(data)); err != nil {
		a.internal(w, r, err)
		return
	}
	f, err = a.store.CreateFile(r.Context(), f)
	if err != nil {
		a.deleteBlobs(f.BlobKey, f.ThumbKey)
		a.internal(w, r, err)
		return
	}
	at := f.Attachment
	a.signAttachment(&at)
	writeJSON(w, http.StatusCreated, at)
}

func (a *API) deleteBlobs(key string, thumb *string) {
	ctx := context.Background()
	_ = a.blobs.Delete(ctx, key)
	if thumb != nil {
		_ = a.blobs.Delete(ctx, *thumb)
	}
}

var inlineTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// download serves a file to anyone holding a valid signed link (so <img src> works
// without headers). Links come only from API responses to conversation members.
func (a *API) download(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	variant := r.PathValue("variant")
	exp, _ := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	sig := r.URL.Query().Get("sig")
	if err != nil || (variant != "o" && variant != "t" && variant != "p") || time.Now().Unix() > exp ||
		!hmac.Equal([]byte(sig), []byte(a.sign(id, variant, exp))) {
		writeError(w, http.StatusForbidden, "invalid_link", "this link is invalid or has expired")
		return
	}
	var f store.File
	if variant == "p" {
		f.Name, f.ContentType = "preview", "image/*" // the real type is found from the contents
		f.BlobKey, err = a.store.PreviewImage(r.Context(), id)
	} else {
		f, err = a.store.File(r.Context(), id)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	key, ct := f.BlobKey, f.ContentType
	if variant == "t" {
		if f.ThumbKey == nil {
			writeError(w, http.StatusNotFound, "file_not_found", "no preview for this file")
			return
		}
		key, ct = *f.ThumbKey, ""
	} else if variant == "p" {
		ct = ""
	}
	rd, err := a.blobs.Open(r.Context(), key)
	if errors.Is(err, blob.ErrNotFound) {
		writeError(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer rd.Close()
	h := w.Header()
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	disposition := "attachment"
	if inlineTypes[f.ContentType] || variant == "p" {
		disposition = "inline"
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	// Never let an uploaded file run as a page on our origin.
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", time.Time{}, rd)
}

// ---- profile ----

func (a *API) updateMe(w http.ResponseWriter, r *http.Request) {
	var req UpdateMeRequest
	if !readJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	if req.DisplayName != nil {
		name := strings.TrimSpace(*req.DisplayName)
		if name == "" || utf8.RuneCountInString(name) > 64 {
			writeError(w, http.StatusBadRequest, "invalid_display_name", "display name must be 1-64 characters")
			return
		}
		var err error
		if u, err = a.store.SetDisplayName(r.Context(), u.ID, name); err != nil {
			a.internal(w, r, err)
			return
		}
		a.publishUser(r.Context(), u)
	}
	writeJSON(w, http.StatusOK, u)
}

// setAvatar takes an image as the raw body and stores a 256px square crop.
func (a *API) setAvatar(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAvatarBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "avatars can be at most 10 MB")
		return
	}
	img, err := media.Avatar(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_image", "use a PNG, JPEG, GIF or WebP image")
		return
	}
	key := newBlobID() // clients see only the id, not the path
	if err := a.blobs.Put(r.Context(), avatarKey(key), bytes.NewReader(img)); err != nil {
		a.internal(w, r, err)
		return
	}
	a.replaceAvatar(w, r, &key)
}

func (a *API) clearAvatar(w http.ResponseWriter, r *http.Request) { a.replaceAvatar(w, r, nil) }

func (a *API) replaceAvatar(w http.ResponseWriter, r *http.Request, key *string) {
	u := currentUser(r)
	old, err := a.store.SetAvatar(r.Context(), u.ID, key)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if old != nil {
		_ = a.blobs.Delete(r.Context(), avatarKey(*old))
		_ = a.blobs.Delete(r.Context(), *old) // where avatars were before they had a folder
	}
	u.Avatar = key
	a.publishUser(r.Context(), u)
	writeJSON(w, http.StatusOK, u)
}

// avatar serves an avatar by its unguessable key; keys change whenever the image does.
func (a *API) avatar(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	ok, err := a.store.AvatarExists(r.Context(), key)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	var rd io.ReadSeekCloser
	if ok {
		rd, err = a.blobs.Open(r.Context(), avatarKey(key))
		if errors.Is(err, blob.ErrNotFound) { // where avatars were before they had a folder
			rd, err = a.blobs.Open(r.Context(), key)
		}
	}
	if !ok || err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such avatar")
		return
	}
	defer rd.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, rd)
}

// publishUser tells everyone who shares a conversation with u about the change.
func (a *API) publishUser(ctx context.Context, u store.User) {
	ids, err := a.store.Contacts(ctx, u.ID)
	if err != nil {
		a.log.Error("load contacts", "err", err)
		return
	}
	a.publish(append(ids, u.ID), "user.updated", u)
}

// Janitor deletes uploads that were never sent, once an hour, until ctx is done.
func (a *API) Janitor(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		keys, err := a.store.DeleteStaleUploads(ctx, time.Now().Add(-24*time.Hour))
		if err != nil && ctx.Err() == nil {
			a.log.Error("clean up uploads", "err", err)
		}
		for _, k := range keys {
			_ = a.blobs.Delete(ctx, k)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
