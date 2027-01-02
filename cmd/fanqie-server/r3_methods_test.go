package main

import (
	"strings"
	"testing"
)

func TestR3MethodRegistration(t *testing.T) {
	g := newGateway()
	for _, name := range []string{"searchTab", "authorProfile", "userProfileTab", "userCreation", "userDiscussion", "audioFeed", "search_tab", "author_profile", "user_profile_tab", "audio_feed"} {
		if _, ok := g.methods[name]; !ok {
			t.Fatalf("missing method %s", name)
		}
	}
	for _, name := range []string{"searchTab", "authorProfile", "userProfileTab", "userCreation", "userDiscussion", "audioFeed"} {
		if _, ok := coalesceReadMethods[name]; !ok {
			t.Fatalf("coalesceReadMethods missing %s", name)
		}
	}
}

func TestR3ParamGuards(t *testing.T) {
	g := newGateway()
	if _, err := g.methods["searchTab"](map[string]any{"query": " "}); err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("searchTab empty query err = %v", err)
	}
	if _, err := g.methods["audioFeed"](map[string]any{"offset": float64(12)}); err == nil || !strings.Contains(err.Error(), "cellId") {
		t.Fatalf("audioFeed missing cellId err = %v", err)
	}
}
