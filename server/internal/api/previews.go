package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"meown/server/internal/preview"
	"meown/server/internal/store"
)

// previews looks up the first link of new messages in the background, and adds what it finds
// under the message. The server does it, with its own copy of the image, so that opening a chat
// doesn't tell other sites who is reading.
type previews struct {
	api    *API
	client *http.Client
	log    *slog.Logger
	queue  chan previewJob
}

type previewJob struct {
	msgID, convID int64
	link          string
}

func newPreviews(a *API) *previews {
	p := &previews{api: a, client: outsideClient(a.opts.AllowPrivateWebhooks, 8*time.Second), log: a.log, queue: make(chan previewJob, 200)}
	p.client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "http" && r.URL.Scheme != "https" {
			return errors.New("too many redirects")
		}
		r.Header.Del("Referer")
		return nil
	}
	for range 2 {
		go p.work()
	}
	return p
}

// message looks up the message's first link, if it has one.
func (p *previews) message(m store.Message) {
	link := preview.FirstLink(m.Body)
	if link == "" || p.api.opts.NoLinkPreviews {
		return
	}
	select {
	case p.queue <- previewJob{m.ID, m.ConversationID, link}:
	default:
		p.log.Warn("preview queue full; skipping a link", "message_id", m.ID)
	}
}

func (p *previews) work() {
	for job := range p.queue {
		// The link itself is private, so it stays out of the log.
		if err := p.add(job); err != nil {
			p.log.Info("no link preview", "message_id", job.msgID, "err", reasonOnly(err))
		}
	}
}

func (p *previews) add(job previewJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	found, err := preview.Fetch(ctx, p.client, job.link)
	if err != nil {
		return err
	}
	lp := store.LinkPreview{URL: job.link, Site: found.Site, Title: found.Title, Description: found.Description, ImageOnly: found.ImageOnly}
	var key *string
	if found.Image != nil {
		k := uploadKey("previews", job.convID, "")
		if err := p.api.blobs.Put(ctx, k, bytes.NewReader(found.Image)); err != nil {
			return err
		}
		key, lp.Width, lp.Height = &k, &found.Width, &found.Height
	}
	added, err := p.api.store.AddPreview(ctx, job.msgID, lp, key)
	if (err != nil || !added) && key != nil {
		_ = p.api.blobs.Delete(ctx, *key)
	}
	if err != nil || !added {
		return err
	}
	m, err := p.api.store.Message(ctx, job.msgID)
	if err != nil {
		return err
	}
	p.api.publishMessage(ctx, "message.updated", m)
	return nil
}

// reasonOnly drops the URL that errors from net/http include.
func reasonOnly(err error) error {
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) && ue.Unwrap() != nil {
		return ue.Unwrap()
	}
	return err
}

func (a *API) dropPreview(ctx context.Context, msgID int64) error {
	key, err := a.store.RemovePreview(ctx, msgID)
	if key != nil {
		_ = a.blobs.Delete(ctx, *key)
	}
	return err
}

// deletePreview lets the author take the preview off a message. The link stays.
func (a *API) deletePreview(w http.ResponseWriter, r *http.Request) {
	id, mi, ok := a.loadMessage(w, r)
	if !ok {
		return
	}
	if mi.AuthorID != currentUser(r).ID {
		writeError(w, http.StatusForbidden, "forbidden", "you can only remove previews from your own messages")
		return
	}
	if err := a.dropPreview(r.Context(), id); err != nil {
		a.internal(w, r, err)
		return
	}
	m, err := a.store.Message(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.publishMessage(r.Context(), "message.updated", m)
	w.WriteHeader(http.StatusNoContent)
}
