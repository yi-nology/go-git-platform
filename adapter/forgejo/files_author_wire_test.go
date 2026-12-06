package forgejo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_CreateFileCarriesAuthor pins the file-write author mapping:
// provider.FileOptions.Author/Email used to be forwarded by the family layer
// and then dropped by the SDK port, so the commit landed under the token
// user instead of the requested identity.
func TestForgejo_CreateFileCarriesAuthor(t *testing.T) {
	var mu sync.Mutex
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Unlock()
			writeJSON(w, map[string]any{"commit": map[string]any{"sha": "abc123"}})
			return
		}
		writeJSON(w, map[string]any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	_, err := p.CreateFile(context.Background(), "owner", "repo", provider.FileOptions{
		Path: "a.txt", Content: "hi", Message: "add a", Branch: "main",
		Author: "Dev", Email: "dev@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	author, ok := body["author"].(map[string]any)
	if !ok {
		t.Fatalf("wire body has no author object: %v", body)
	}
	if author["name"] != "Dev" || author["email"] != "dev@example.com" {
		t.Fatalf("author = %v, want {name:Dev email:dev@example.com}", author)
	}
}
