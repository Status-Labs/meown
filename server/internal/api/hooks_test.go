package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHookClientBlocksPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if _, err := hookClient(false, time.Second).Get(srv.URL); !errors.Is(err, errPrivateAddr) {
		t.Fatalf("loopback webhook allowed: %v", err)
	}
	if _, err := hookClient(true, time.Second).Get(srv.URL); err != nil {
		t.Fatalf("allowPrivate: %v", err)
	}
}
