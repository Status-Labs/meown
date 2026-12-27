// Package preview finds out what a link leads to: a page's title, description and image, from the
// tags sites provide for this (Open Graph), or the image a link points at.
package preview

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"meown/server/internal/media"
)

const (
	maxPage   = 2 << 20
	maxImage  = 8 << 20
	maxPixels = 16_000_000
)

type Preview struct {
	Site, Title, Description string
	ImageOnly                bool
	Image                    []byte // nil if there is none
	Width, Height            int
}

var linkRE = regexp.MustCompile("https?://[^\\s<>\"`]+")

// FirstLink returns the first web link in a message, or "".
// The web client's linkify (web/src/main.rs) finds links the same way.
func FirstLink(body string) string {
	s := linkRE.FindString(body)
	for {
		t := strings.TrimRight(s, ".,;:!?'*_")
		if !strings.Contains(t, "(") {
			t = strings.TrimSuffix(t, ")")
		}
		if t == s {
			break
		}
		s = t
	}
	if u, err := url.Parse(s); err != nil || u.Host == "" || u.User != nil || len(s) > 2000 {
		return ""
	}
	return s
}

// ErrNothing means the link has nothing to show.
var ErrNothing = errors.New("nothing to preview")

// Fetch loads a link and its image. The client decides which addresses may be reached.
func Fetch(ctx context.Context, c *http.Client, link string) (Preview, error) {
	body, ct, final, err := get(ctx, c, link, "text/html,image/*;q=0.9", maxPage, maxImage)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Site: strings.TrimPrefix(final.Hostname(), "www.")}
	if strings.HasPrefix(ct, "image/") {
		p.ImageOnly = true
		if !p.setImage(body) {
			return p, ErrNothing
		}
		return p, nil
	}
	if ct != "text/html" && ct != "application/xhtml+xml" {
		return p, ErrNothing
	}
	tags := metaTags(string(body))
	first := func(names ...string) string {
		for _, n := range names {
			if v := tags[n]; len(v) > 0 && v[0] != "" {
				return v[0]
			}
		}
		return ""
	}
	p.Title = clean(first("og:title", "twitter:title", "title"), 200)
	p.Description = clean(first("og:description", "twitter:description", "description"), 300)
	if s := clean(first("og:site_name"), 60); s != "" {
		p.Site = s
	}
	if img := pickImage(append(tags["og:image"], tags["twitter:image"]...)); img != "" {
		if u, err := final.Parse(img); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			// Without its image the rest is still worth showing.
			if data, ct, _, err := get(ctx, c, u.String(), "image/*", 0, maxImage); err == nil && strings.HasPrefix(ct, "image/") {
				if p.setImage(data) {
					p.ImageOnly = ct == "image/gif"
				}
			}
		}
	}
	if p.Image == nil && (p.Title == "" || p.Description == "") { // a bare title says little more than the link
		return p, ErrNothing
	}
	return p, nil
}

// get reads a URL. Pages are cut off at maxPage, as their tags come first; a larger image is an error.
func get(ctx context.Context, c *http.Client, link, accept string, maxPage, maxImage int64) ([]byte, string, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, "", nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; MeownLinkPreview/1; +https://github.com/Status-Labs/meown)")
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en")
	resp, err := c.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	limit := maxPage
	if strings.HasPrefix(ct, "image/") {
		limit = maxImage + 1
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err == nil && strings.HasPrefix(ct, "image/") && int64(len(b)) > maxImage {
		err = errors.New("image too large")
	}
	return b, ct, resp.Request.URL, err
}

// setImage keeps the image if it's one browsers can show, scaled down unless it's a GIF.
func (p *Preview) setImage(data []byte) bool {
	info := media.Inspect(data, "")
	if !info.Image || info.Width*info.Height > maxPixels || info.Width < 32 || info.Height < 32 {
		return false
	}
	p.Image, p.Width, p.Height = data, info.Width, info.Height
	if small, _, err := media.Thumbnail(data, info); err == nil && small != nil {
		p.Image = small
	}
	return true
}

// pickImage prefers a GIF, so animations play; some sites list other formats first.
func pickImage(images []string) string {
	for _, s := range images {
		if u, err := url.Parse(s); err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".gif") {
			return s
		}
	}
	if len(images) > 0 {
		return images[0]
	}
	return ""
}

var (
	metaRE  = regexp.MustCompile(`(?i)<meta\s(?:[^>"']|"[^"]*"|'[^']*')*>`)
	attrRE  = regexp.MustCompile(`(?i)([a-z:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	titleRE = regexp.MustCompile(`(?i)<title[^>]*>([^<]*)`)
)

// metaTags collects a page's <meta> tags by name or property, plus its <title> as "title".
func metaTags(page string) map[string][]string {
	tags := map[string][]string{}
	for _, tag := range metaRE.FindAllString(page, 300) {
		var name, content string
		for _, a := range attrRE.FindAllStringSubmatch(tag, -1) {
			v := html.UnescapeString(a[2] + a[3] + a[4])
			switch strings.ToLower(a[1]) {
			case "name", "property":
				name = strings.ToLower(v)
			case "content":
				content = v
			}
		}
		if name == "og:image:url" || name == "og:image:secure_url" {
			name = "og:image"
		}
		if name != "" && name != "title" && content != "" {
			tags[name] = append(tags[name], strings.TrimSpace(content))
		}
	}
	if t := titleRE.FindStringSubmatch(page); t != nil {
		tags["title"] = []string{html.UnescapeString(t[1])}
	}
	return tags
}

// clean makes text from a page fit to show: one line, valid, and at most n characters.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
	}
	return s
}
