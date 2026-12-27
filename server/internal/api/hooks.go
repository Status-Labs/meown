package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"syscall"
	"time"

	"meown/server/internal/store"
)

// Webhook requests carry
//
//	X-Meown-Timestamp: <unix seconds>
//	X-Meown-Signature: v1=<hex HMAC-SHA256 of "<timestamp>.<body>" keyed by the bot's webhook secret>
//
// so a bot can check that a request came from this server and isn't a replay.
func signHook(secret string, ts int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.", ts)
	m.Write(body)
	return "v1=" + hex.EncodeToString(m.Sum(nil))
}

var errPrivateAddr = errors.New("the address is private")

// Ranges that lead nowhere public, or back inside through a translation.
var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(specialRanges, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// outsideClient makes requests to addresses that people and bots give us. Unless allowPrivate is set it refuses to connect to
// loopback, private and link-local addresses, checked on the resolved IP at dial time so DNS
// tricks and redirects can't lead to internal services.
func outsideClient(allowPrivate bool, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: timeout}
	if !allowPrivate {
		d.Control = func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if !publicAddr(ap.Addr()) {
				return errPrivateAddr
			}
			return nil
		}
	}
	tr := &http.Transport{DialContext: d.DialContext, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: timeout, ResponseHeaderTimeout: timeout}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // a redirect could point anywhere; bots must give the final URL
	}}
}

type hookJob struct {
	msg         store.Message
	authorIsBot bool
}

// hooks delivers message events to bot webhooks in the background, so sending never waits on bots.
type hooks struct {
	store  *store.Store
	client *http.Client
	log    *slog.Logger
	queue  chan hookJob
}

func newHooks(s *store.Store, log *slog.Logger, allowPrivate bool) *hooks {
	h := &hooks{store: s, client: outsideClient(allowPrivate, 5*time.Second), log: log, queue: make(chan hookJob, 1000)}
	for range 4 {
		go h.work()
	}
	return h
}

// message queues delivery of a new message to the webhooks of the bots in its conversation.
// Messages by bots aren't delivered to other bots, so two bots can't loop.
func (h *hooks) message(msg store.Message, authorIsBot bool) {
	if authorIsBot {
		return
	}
	select {
	case h.queue <- hookJob{msg, authorIsBot}:
	default:
		h.log.Warn("webhook queue full; dropping event", "message_id", msg.ID)
	}
}

func (h *hooks) work() {
	for job := range h.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		targets, err := h.store.WebhookTargets(ctx, job.msg.ConversationID)
		if err != nil {
			h.log.Error("webhook targets", "err", err)
		}
		for _, t := range targets {
			if t.BotID == job.msg.AuthorID {
				continue
			}
			body, _ := json.Marshal(map[string]any{"type": "message.created", "bot_id": t.BotID, "message": job.msg})
			// Retry network errors and 5xx twice, backing off; give up after that.
			for attempt, wait := 0, time.Second; attempt < 3; attempt, wait = attempt+1, wait*4 {
				_, status, err := h.post(ctx, t, body)
				if err == nil && status < 500 {
					break
				}
				h.log.Warn("webhook delivery failed", "bot_id", t.BotID, "status", status, "err", err, "attempt", attempt+1)
				if errors.Is(err, errPrivateAddr) || attempt == 2 {
					break
				}
				select {
				case <-time.After(wait):
				case <-ctx.Done():
				}
			}
		}
		cancel()
	}
}

// post sends a signed event and returns the response body (up to 64 KB) and status.
func (h *hooks) post(ctx context.Context, t store.Hook, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	ts := time.Now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Meown-Webhook/1")
	req.Header.Set("X-Meown-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Meown-Signature", signHook(t.Secret, ts, body))
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return b, resp.StatusCode, err
}
