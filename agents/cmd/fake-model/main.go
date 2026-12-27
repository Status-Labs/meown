// Command fake-model serves a stand-in for the model providers on 127.0.0.1:8898, for trying
// agents without a key or any cost. See package fakemodel for what to say to it.
//
//	go run ./cmd/fake-model
//	MEOWN_AGENT_KEY=fake meown-runner run -base-url http://127.0.0.1:8898 -model any "RUN: ls -la"
package main

import (
	"flag"
	"log"
	"net/http"

	"meown/agents/internal/fakemodel"
)

func main() {
	key := flag.String("key", "fake", "the API key to accept")
	flag.Parse()
	log.Printf("listening on http://127.0.0.1:8898; the key is %q", *key)
	log.Fatal(http.ListenAndServe("127.0.0.1:8898", &fakemodel.Server{Key: *key, Forget: true}))
}
