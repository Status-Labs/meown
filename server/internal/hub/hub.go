// Package hub fans real-time events out to connected clients.
package hub

import "sync"

// Client is one live connection. Events arrive on Send; the hub closes Send
// if the client falls too far behind, and the connection should then close.
type Client struct {
	UserID int64
	Send   chan []byte
}

type Hub struct {
	mu      sync.Mutex
	clients map[int64]map[*Client]struct{}
}

func New() *Hub { return &Hub{clients: map[int64]map[*Client]struct{}{}} }

// Register adds a connection; first reports whether the user just came online.
func (h *Hub) Register(userID int64) (c *Client, first bool) {
	c = &Client{UserID: userID, Send: make(chan []byte, 256)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[userID] == nil {
		h.clients[userID] = map[*Client]struct{}{}
		first = true
	}
	h.clients[userID][c] = struct{}{}
	return c, first
}

func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(c)
}

// Online returns which of the given users have at least one live connection.
func (h *Hub) Online(userIDs []int64) []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []int64{}
	for _, id := range userIDs {
		if len(h.clients[id]) > 0 {
			out = append(out, id)
		}
	}
	return out
}

func (h *Hub) remove(c *Client) {
	set := h.clients[c.UserID]
	if _, ok := set[c]; !ok {
		return
	}
	delete(set, c)
	if len(set) == 0 {
		delete(h.clients, c.UserID)
	}
	close(c.Send)
}

// Publish sends an encoded event to every connection of the given users.
// It never blocks: a client whose buffer is full is dropped and must reconnect and catch up.
func (h *Hub) Publish(userIDs []int64, event []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range userIDs {
		for c := range h.clients[id] {
			select {
			case c.Send <- event:
			default:
				h.remove(c)
			}
		}
	}
}

// Disconnect drops every connection of a user (e.g. a deleted bot); their clients see the close.
func (h *Hub) Disconnect(userID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients[userID] {
		h.remove(c)
	}
}
