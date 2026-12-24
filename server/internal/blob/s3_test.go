package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The "GET Object" example from the AWS Signature V4 for S3 documentation.
func TestS3SignatureMatchesAWSExample(t *testing.T) {
	s := &S3{cfg: S3Config{Region: "us-east-1", AccessKey: "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}}
	s.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	s.sign(req, nil)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, " +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("signature mismatch\n got %s\nwant %s", got, want)
	}
}

// fakeS3 is an in-memory path-style bucket that honors Range like S3 does.
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
	gets int
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=ak/") || r.Header.Get("X-Amz-Date") == "" {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.URL.Path
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objs[key] = b
	case http.MethodHead, http.MethodGet:
		b, ok := f.objs[key]
		if !ok {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			return
		}
		f.gets++
		var start int
		if rg := r.Header.Get("Range"); rg != "" {
			fmt.Sscanf(rg, "bytes=%d-", &start)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(b)-1, len(b)))
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write(b[start:])
	case http.MethodDelete:
		delete(f.objs, key)
		w.WriteHeader(http.StatusNoContent)
	}
}

func TestS3Store(t *testing.T) {
	fake := &fakeS3{objs: map[string][]byte{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s, err := NewS3(S3Config{Endpoint: srv.URL, Bucket: "bkt", AccessKey: "ak", SecretKey: "sk", Prefix: "files/", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	testStore(t, s)
	if fake.gets == 0 {
		t.Error("no GETs reached the fake server")
	}
}

func TestDiskStore(t *testing.T) {
	d, err := NewDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testStore(t, d)
}

// TestS3Live runs the same checks against a real bucket when MEOWN_TEST_S3_* is set, e.g. a
// Tigris dev bucket: MEOWN_TEST_S3_BUCKET, MEOWN_TEST_S3_ACCESS_KEY, MEOWN_TEST_S3_SECRET_KEY
// (and optionally MEOWN_TEST_S3_ENDPOINT, default https://t3.storage.dev).
func TestS3Live(t *testing.T) {
	bucket := os.Getenv("MEOWN_TEST_S3_BUCKET")
	if bucket == "" {
		t.Skip("MEOWN_TEST_S3_BUCKET not set")
	}
	endpoint := os.Getenv("MEOWN_TEST_S3_ENDPOINT")
	if endpoint == "" {
		endpoint = "https://t3.storage.dev"
	}
	s, err := NewS3(S3Config{Endpoint: endpoint, Bucket: bucket, AccessKey: os.Getenv("MEOWN_TEST_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("MEOWN_TEST_S3_SECRET_KEY"), Prefix: "meown-test/"})
	if err != nil {
		t.Fatal(err)
	}
	testStore(t, s)
}

func testStore(t *testing.T, s Store) {
	t.Helper()
	id := fmt.Sprintf("key%d", time.Now().UnixNano())
	testKey(t, s, id) // the form used before keys were paths
	testKey(t, s, "attachments/date=2026-12-24/conversation_id=7/"+id+".txt")
	for _, bad := range []string{"../../etc/passwd", "attachments/../../secret", "/etc/passwd", "a//bcdefgh", "avatars/.hidden"} {
		if err := s.Put(context.Background(), bad, strings.NewReader("x")); err == nil {
			t.Fatalf("key %q was accepted", bad)
		}
	}
}

func testKey(t *testing.T, s Store, key string) {
	t.Helper()
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789"), 1000)
	if err := s.Put(ctx, key, bytes.NewReader(data)); err != nil {
		t.Fatalf("put: %v", err)
	}
	rd, err := s.Open(ctx, key)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	all, err := io.ReadAll(rd)
	if err != nil || !bytes.Equal(all, data) {
		t.Fatalf("read all: %v, %d bytes", err, len(all))
	}
	// Serve a byte range the way the file download handler does.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/f", nil)
	req.Header.Set("Range", "bytes=5000-5009")
	rd.Seek(0, io.SeekStart)
	http.ServeContent(rec, req, "f.txt", time.Time{}, rd)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "0123456789" {
		t.Fatalf("range: %d %q", rec.Code, rec.Body.String())
	}
	rd.Close()

	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.Open(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open after delete: %v", err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("delete twice: %v", err)
	}
	if _, err := s.Open(ctx, "../etc/passwd"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad key: %v", err)
	}
}
