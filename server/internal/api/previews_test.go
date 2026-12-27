package api_test

import (
	"bytes"
	"image"
	"image/color/palette"
	"image/gif"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"meown/server/internal/store"
)

func TestLinkPreview(t *testing.T) {
	var img bytes.Buffer
	if err := gif.Encode(&img, image.NewPaletted(image.Rect(0, 0, 64, 48), palette.Plan9), nil); err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gif":
			io.WriteString(w, `<!DOCTYPE html><head><title>x</title><meta property="og:title" content="Metal &amp; more"/>
				<meta content="/a.webp" property="og:image"><meta property='og:image' content='/a.gif'></head>`)
		case "/a.gif":
			w.Header().Set("Content-Type", "image/gif")
			w.Write(img.Bytes())
		case "/page":
			io.WriteString(w, `<!DOCTYPE html><title>A page</title><meta name=description content="What it says">`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	srv := newServer(t)
	alice, bob := signup(t, srv, "alice"), signup(t, srv, "bob")
	var dm store.Conversation
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, &dm)
	msgs := "/conversations/" + itoa(dm.ID) + "/messages"
	events := bob.events()

	var m store.Message
	alice.do("POST", msgs, map[string]any{"body": "so good " + site.URL + "/gif!"}, &m)
	expectEvent(t, events, "message.updated")
	latest := func() store.Message {
		var list struct{ Messages []store.Message }
		bob.do("GET", msgs, nil, &list)
		return list.Messages[len(list.Messages)-1]
	}
	p := latest().Preview
	if p == nil || !p.ImageOnly || p.Title != "Metal & more" || p.ImageURL == nil || *p.Width != 64 || p.URL != site.URL+"/gif" {
		t.Fatalf("gif preview: %+v", p)
	}
	res, err := http.Get(srv.URL + *p.ImageURL)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/gif" || !bytes.Equal(got, img.Bytes()) {
		t.Fatalf("image: %d %s, %d bytes", res.StatusCode, res.Header.Get("Content-Type"), len(got))
	}
	// A link to the preview mustn't open the file with the same id.
	if res, _ := http.Get(srv.URL + strings.Replace(*p.ImageURL, "/p/", "/o/", 1)); res.StatusCode != 403 {
		t.Fatalf("preview link used for a file: %d", res.StatusCode)
	}

	// Editing around the link keeps the preview; a different link replaces it.
	mpath := "/messages/" + itoa(m.ID)
	alice.do("PATCH", mpath, map[string]string{"body": "SO good " + site.URL + "/gif"}, nil)
	expectEvent(t, events, "message.updated")
	if latest().Preview == nil {
		t.Fatal("editing the text removed the preview")
	}
	alice.do("PATCH", mpath, map[string]string{"body": site.URL + "/page"}, nil)
	expectEvent(t, events, "message.updated") // the edit
	expectEvent(t, events, "message.updated") // the new preview
	if p := latest().Preview; p == nil || p.ImageOnly || p.Title != "A page" || p.Description != "What it says" || p.ImageURL != nil {
		t.Fatalf("page preview: %+v", p)
	}

	if s := bob.do("DELETE", mpath+"/preview", nil, nil); s != 403 {
		t.Fatalf("removing someone else's preview: %d", s)
	}
	if s := alice.do("DELETE", mpath+"/preview", nil, nil); s != 204 || latest().Preview != nil {
		t.Fatalf("remove preview: %d", s)
	}
}
