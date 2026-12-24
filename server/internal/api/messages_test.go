package api_test

import (
	"net/url"
	"testing"

	"meown/server/internal/store"
)

func TestEditDeleteReactReply(t *testing.T) {
	srv := newServer(t)
	alice, bob, carol := signup(t, srv, "alice"), signup(t, srv, "bob"), signup(t, srv, "carol")
	var dm, other store.Conversation
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, &dm)
	alice.do("POST", "/dms", map[string]string{"username": "carol"}, &other)
	msgs := "/conversations/" + itoa(dm.ID) + "/messages"
	bobEvents := bob.events()

	var m1, elsewhere store.Message
	alice.do("POST", msgs, map[string]any{"body": "launch plan is ready"}, &m1)
	alice.do("POST", "/conversations/"+itoa(other.ID)+"/messages", map[string]any{"body": "hi carol"}, &elsewhere)
	mpath := "/messages/" + itoa(m1.ID)

	// Edit: author only.
	if s := bob.do("PATCH", mpath, map[string]string{"body": "hacked"}, nil); s != 403 {
		t.Fatalf("non-author edit: %d", s)
	}
	if s := carol.do("PATCH", mpath, map[string]string{"body": "hacked"}, nil); s != 404 {
		t.Fatalf("outsider edit: %d", s)
	}
	var edited store.Message
	if s := alice.do("PATCH", mpath, map[string]string{"body": "launch plan v2 is ready"}, &edited); s != 200 ||
		edited.Body != "launch plan v2 is ready" || edited.EditedAt == nil {
		t.Fatalf("edit: %d %+v", s, edited)
	}
	expectEvent(t, bobEvents, "message.updated")

	// Replies quote the original and must stay in the conversation.
	var reply store.Message
	bob.do("POST", msgs, map[string]any{"body": "looks good", "reply_to_id": m1.ID}, &reply)
	if reply.ReplyTo == nil || reply.ReplyTo.ID != m1.ID || reply.ReplyTo.Body != "launch plan v2 is ready" {
		t.Fatalf("reply: %+v", reply.ReplyTo)
	}
	if s := bob.do("POST", msgs, map[string]any{"body": "x", "reply_to_id": elsewhere.ID}, nil); s != 400 {
		t.Fatalf("cross-conversation reply: %d", s)
	}

	// Reactions toggle per user, in order.
	var got store.Message
	bob.do("PUT", mpath+"/reactions/"+url.PathEscape("👍"), nil, nil)
	alice.do("PUT", mpath+"/reactions/"+url.PathEscape("👍"), nil, nil)
	alice.do("PUT", mpath+"/reactions/"+url.PathEscape("🎉"), nil, &got)
	if len(got.Reactions) != 2 || got.Reactions[0].Emoji != "👍" || len(got.Reactions[0].UserIDs) != 2 || got.Reactions[0].UserIDs[0] != bob.id {
		t.Fatalf("reactions: %+v", got.Reactions)
	}
	bob.do("DELETE", mpath+"/reactions/"+url.PathEscape("👍"), nil, &got)
	if len(got.Reactions[0].UserIDs) != 1 || got.Reactions[0].UserIDs[0] != alice.id {
		t.Fatalf("unreact: %+v", got.Reactions)
	}
	if s := carol.do("PUT", mpath+"/reactions/x", nil, nil); s != 404 {
		t.Fatalf("outsider react: %d", s)
	}
	if s := bob.do("PUT", mpath+"/reactions/"+url.PathEscape("a b"), nil, nil); s != 400 {
		t.Fatalf("bad emoji: %d", s)
	}

	// Delete: not someone else's; the message disappears and quotes show it was deleted.
	if s := bob.do("DELETE", mpath, nil, nil); s != 403 {
		t.Fatalf("non-author delete: %d", s)
	}
	if s := alice.do("DELETE", mpath, nil, nil); s != 204 {
		t.Fatalf("delete: %d", s)
	}
	expectEvent(t, bobEvents, "message.deleted")
	var res struct{ Messages []store.Message }
	bob.do("GET", msgs, nil, &res)
	if len(res.Messages) != 1 || res.Messages[0].ID != reply.ID || !res.Messages[0].ReplyTo.Deleted || res.Messages[0].ReplyTo.Body != "" {
		t.Fatalf("after delete: %+v", res.Messages)
	}
	if s := alice.do("PATCH", mpath, map[string]string{"body": "back"}, nil); s != 404 {
		t.Fatalf("edit deleted: %d", s)
	}
}

func TestReadStateTypingPresenceSearch(t *testing.T) {
	srv := newServer(t)
	alice, bob, carol := signup(t, srv, "alice"), signup(t, srv, "bob"), signup(t, srv, "carol")
	var dm store.Conversation
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, &dm)
	msgs := "/conversations/" + itoa(dm.ID) + "/messages"
	var last store.Message
	for _, b := range []string{"first", "second", "launch plan tomorrow"} {
		alice.do("POST", msgs, map[string]any{"body": b}, &last)
	}

	unread := func(c *client) int {
		var res struct{ Conversations []store.Conversation }
		c.do("GET", "/conversations", nil, &res)
		return *res.Conversations[0].UnreadCount
	}
	if n := unread(bob); n != 3 {
		t.Fatalf("bob unread: %d", n)
	}
	if n := unread(alice); n != 0 {
		t.Fatalf("own messages aren't unread: %d", n)
	}
	bobPhone := bob.events()
	bob.do("POST", "/conversations/"+itoa(dm.ID)+"/read", map[string]int64{"message_id": last.ID}, nil)
	expectEvent(t, bobPhone, "conversation.read")
	bob.do("POST", "/conversations/"+itoa(dm.ID)+"/read", map[string]int64{"message_id": 1}, nil)
	if n := unread(bob); n != 0 {
		t.Fatalf("after read (and an older read): %d", n)
	}

	// Typing goes to the others in the conversation only.
	aliceEvents := alice.events()
	bob.do("POST", "/conversations/"+itoa(dm.ID)+"/typing", nil, nil)
	expectEvent(t, aliceEvents, "typing")
	if s := carol.do("POST", "/conversations/"+itoa(dm.ID)+"/typing", nil, nil); s != 404 {
		t.Fatalf("outsider typing: %d", s)
	}

	// Presence: bob's socket is open, carol isn't a contact.
	var p struct{ Online []int64 }
	alice.do("GET", "/presence", nil, &p)
	if len(p.Online) != 1 || p.Online[0] != bob.id {
		t.Fatalf("presence: %+v", p)
	}

	// Search: prefix words, only conversations you're in.
	var res struct{ Messages []store.Message }
	bob.do("GET", "/search?q="+url.QueryEscape("lau PLA"), nil, &res)
	if len(res.Messages) != 1 || res.Messages[0].Body != "launch plan tomorrow" {
		t.Fatalf("search: %+v", res.Messages)
	}
	carol.do("GET", "/search?q=launch", nil, &res)
	if len(res.Messages) != 0 {
		t.Fatalf("carol sees others' messages: %+v", res.Messages)
	}
	bob.do("GET", "/search?q="+url.QueryEscape("&|!(:*"), nil, &res)
	if len(res.Messages) != 0 {
		t.Fatalf("punctuation-only search: %+v", res.Messages)
	}

	// around: a window containing the message, for jumping to a search result.
	bob.do("GET", msgs+"?around="+itoa(last.ID-1)+"&limit=2", nil, &res)
	if len(res.Messages) != 2 || res.Messages[0].ID != last.ID-1 {
		t.Fatalf("around: %+v", res.Messages)
	}
}

func TestOwnerModeratesChannel(t *testing.T) {
	srv := newServer(t)
	owner, member := signup(t, srv, "owner"), signup(t, srv, "member")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var inv store.Invite
	owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", map[string]string{"role": "member"}, &inv)
	member.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)
	general := member.conversations()["general"]
	var m store.Message
	member.do("POST", "/conversations/"+itoa(general.ID)+"/messages", map[string]any{"body": "spam"}, &m)
	if s := owner.do("PATCH", "/messages/"+itoa(m.ID), map[string]string{"body": "x"}, nil); s != 403 {
		t.Fatalf("owner edits others' text: %d", s)
	}
	if s := owner.do("DELETE", "/messages/"+itoa(m.ID), nil, nil); s != 204 {
		t.Fatalf("owner delete: %d", s)
	}
}
