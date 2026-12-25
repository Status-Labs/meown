// Command fake-model serves a stand-in for the model providers on 127.0.0.1:8898, for trying
// agents without a key or any cost. See package fakemodel for what to say to it.
//
//	go run ./cmd/fake-model
//	MEOWN_AGENT_KEY=fake meown-runner run -base-url http://127.0.0.1:8898 -model any "RUN: ls -la"
package main

import (
	"log"
	"net/http"

	"meown/agents/internal/fakemodel"
)

func main() {
	log.Print(`listening on http://127.0.0.1:8898; the key is "fake"`)
	log.Fatal(http.ListenAndServe("127.0.0.1:8898", &fakemodel.Server{Key: "fake"}))
}
