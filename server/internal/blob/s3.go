package blob

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// S3Config describes an S3-compatible bucket, such as Tigris (endpoint https://t3.storage.dev,
// region "auto").
type S3Config struct {
	Endpoint  string // e.g. https://t3.storage.dev
	Bucket    string
	Region    string // default "auto"
	AccessKey string
	SecretKey string
	Prefix    string // optional key prefix, e.g. "files/", to share a bucket
	PathStyle bool   // endpoint/bucket/key instead of bucket.endpoint/key (MinIO needs this)
	Client    *http.Client
}

// S3 stores blobs in an S3-compatible bucket. It signs requests itself (AWS Signature V4)
// to avoid a large SDK dependency; it only needs PUT, HEAD, ranged GET and DELETE.
type S3 struct {
	cfg  S3Config
	base *url.URL
	now  func() time.Time
}

var errInvalidKey = errors.New("invalid blob key")

func NewS3(cfg S3Config) (*S3, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("s3: endpoint, bucket, access key and secret key are required")
	}
	if cfg.Region == "" {
		cfg.Region = "auto"
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 60 * time.Second}
	}
	u, err := url.Parse(strings.TrimSuffix(cfg.Endpoint, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("s3: bad endpoint %q", cfg.Endpoint)
	}
	if !cfg.PathStyle {
		u.Host = cfg.Bucket + "." + u.Host
	}
	return &S3{cfg: cfg, base: u, now: time.Now}, nil
}

func (s *S3) url(key string) string {
	p := "/" + s.cfg.Prefix + key
	if s.cfg.PathStyle {
		p = "/" + s.cfg.Bucket + p
	}
	// Signature V4 signs "=" percent-encoded, so it has to be sent that way.
	return s.base.String() + strings.ReplaceAll(p, "=", "%3D")
}

func (s *S3) do(ctx context.Context, method, key string, body []byte, hdr map[string]string) (*http.Response, error) {
	if !validKey(key) {
		return nil, errInvalidKey
	}
	req, err := http.NewRequestWithContext(ctx, method, s.url(key), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body == nil {
		req.Body, req.ContentLength = http.NoBody, 0
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	s.sign(req, body)
	return s.cfg.Client.Do(req)
}

func (s *S3) Put(ctx context.Context, key string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	var hdr map[string]string
	if ct := mime.TypeByExtension(path.Ext(key)); ct != "" {
		hdr = map[string]string{"Content-Type": ct}
	}
	resp, err := s.do(ctx, http.MethodPut, key, data, hdr)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusOK {
		return s3Error("put", resp)
	}
	return nil
}

func (s *S3) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	resp, err := s.do(ctx, http.MethodHead, key, nil, nil)
	if err != nil {
		if errors.Is(err, errInvalidKey) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	drain(resp)
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, s3Error("head", resp)
	}
	return &s3Object{s: s, ctx: ctx, key: key, size: resp.ContentLength}, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, http.MethodDelete, key, nil, nil)
	if errors.Is(err, errInvalidKey) {
		return nil // invalid keys can't exist
	}
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return s3Error("delete", resp)
	}
	return nil
}

// s3Object reads an object lazily with ranged GETs, so http.ServeContent can seek to serve
// byte ranges without downloading the whole file.
type s3Object struct {
	s         *S3
	ctx       context.Context
	key       string
	size, off int64
	body      io.ReadCloser
}

func (o *s3Object) Read(p []byte) (int, error) {
	if o.off >= o.size {
		return 0, io.EOF
	}
	if o.body == nil {
		resp, err := o.s.do(o.ctx, http.MethodGet, o.key, nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-", o.off)})
		if err != nil {
			return 0, err
		}
		if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
			defer drain(resp)
			return 0, s3Error("get", resp)
		}
		if resp.StatusCode == http.StatusOK && o.off > 0 { // server ignored Range
			if _, err := io.CopyN(io.Discard, resp.Body, o.off); err != nil {
				resp.Body.Close()
				return 0, err
			}
		}
		o.body = resp.Body
	}
	n, err := o.body.Read(p)
	o.off += int64(n)
	if err == io.EOF && o.off < o.size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (o *s3Object) Seek(offset int64, whence int) (int64, error) {
	var off int64
	switch whence {
	case io.SeekStart:
		off = offset
	case io.SeekCurrent:
		off = o.off + offset
	case io.SeekEnd:
		off = o.size + offset
	default:
		return 0, errors.New("s3: bad whence")
	}
	if off < 0 {
		return 0, errors.New("s3: negative position")
	}
	if off != o.off && o.body != nil {
		o.body.Close()
		o.body = nil
	}
	o.off = off
	return off, nil
}

func (o *s3Object) Close() error {
	if o.body != nil {
		return o.body.Close()
	}
	return nil
}

func drain(resp *http.Response) {
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
}

func s3Error(op string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("s3 %s: %s %s", op, resp.Status, strings.TrimSpace(string(b)))
}

// sign adds AWS Signature V4 headers. Signed headers: host, range (if set),
// x-amz-content-sha256 and x-amz-date.
func (s *S3) sign(req *http.Request, body []byte) {
	t := s.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := amzDate[:8]
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payload)

	names := []string{"host"}
	values := map[string]string{"host": req.URL.Host}
	if r := req.Header.Get("Range"); r != "" {
		names = append(names, "range")
		values["range"] = r
	}
	names = append(names, "x-amz-content-sha256", "x-amz-date")
	values["x-amz-content-sha256"], values["x-amz-date"] = payload, amzDate
	var canonHeaders strings.Builder
	for _, n := range names {
		canonHeaders.WriteString(n + ":" + strings.TrimSpace(values[n]) + "\n")
	}
	signed := strings.Join(names, ";")
	uri := req.URL.EscapedPath()
	if uri == "" {
		uri = "/"
	}
	canon := strings.Join([]string{req.Method, uri, canonicalQuery(req.URL.Query()), canonHeaders.String(), signed, payload}, "\n")
	scope := day + "/" + s.cfg.Region + "/s3/aws4_request"
	cs := sha256.Sum256([]byte(canon))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(cs[:])

	k := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), day)
	k = hmacSHA256(k, s.cfg.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.cfg.AccessKey+"/"+scope+
		", SignedHeaders="+signed+", Signature="+sig)
}

func canonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	return strings.ReplaceAll(q.Encode(), "+", "%20")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
