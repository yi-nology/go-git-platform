package tencentcode_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type zipTestEntry struct {
	name string
	body string
}

// buildZipBytes builds an in-memory zip fixture for the changed_files wire
// tests. Entry order is preserved so assertions can pin the parsed order.
func buildZipBytes(t *testing.T, entries ...zipTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatalf("zip create %q: %v", e.name, err)
		}
		if _, err := io.WriteString(w, e.body); err != nil {
			t.Fatalf("zip write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// TestGetCodeReviewChangedFiles_ZipWire pins issue #241: the
// review/{id}/changed_files route returns application/zip (never JSON), so
// the adapter downloads the zip stream and parses its entries into changed
// files — paths/flags from the patch headers, stats from the hunks.
func TestGetCodeReviewChangedFiles_ZipWire(t *testing.T) {
	modDiff := "diff --git a/src/app.go b/src/app.go\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/src/app.go\n" +
		"+++ b/src/app.go\n" +
		"@@ -1,2 +1,3 @@\n" +
		" package app\n" +
		"-old\n" +
		"+new\n" +
		"+added\n"
	newDiff := "diff --git a/docs/readme.md b/docs/readme.md\n" +
		"new file mode 100644\n" +
		"--- /dev/null\n" +
		"+++ b/docs/readme.md\n" +
		"@@ -0,0 +1 @@\n" +
		"+# Readme\n"
	archive := buildZipBytes(t,
		zipTestEntry{name: "src/app.go", body: modDiff},
		zipTestEntry{name: "docs/readme.md", body: newDiff},
	)

	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(recordCalls(&mu, &calls, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/projects/owner/repo/review/7/changed_files" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(archive)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	files, err := p.GetCodeReviewChangedFiles(context.Background(), "owner", "repo", 7)
	if err != nil {
		t.Fatalf("GetCodeReviewChangedFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d changed files, want 2: %+v", len(files), files)
	}
	mod := files[0]
	if mod.OldPath != "src/app.go" || mod.NewPath != "src/app.go" {
		t.Errorf("modified paths = %q/%q, want src/app.go", mod.OldPath, mod.NewPath)
	}
	if mod.Diff != modDiff {
		t.Errorf("modified diff must keep the patch payload, got %q", mod.Diff)
	}
	if mod.Additions != 2 || mod.Deletions != 1 {
		t.Errorf("modified stats = +%d/-%d, want +2/-1", mod.Additions, mod.Deletions)
	}
	if mod.IsNew || mod.IsDeleted || mod.IsRenamed {
		t.Errorf("modified flags = new:%v deleted:%v renamed:%v, want all false", mod.IsNew, mod.IsDeleted, mod.IsRenamed)
	}
	added := files[1]
	if added.NewPath != "docs/readme.md" || !added.IsNew || added.IsDeleted {
		t.Errorf("new-file mapping = path:%q new:%v deleted:%v", added.NewPath, added.IsNew, added.IsDeleted)
	}
	if added.Additions != 1 || added.Deletions != 0 {
		t.Errorf("new-file stats = +%d/-%d, want +1/-0", added.Additions, added.Deletions)
	}

	mu.Lock()
	defer mu.Unlock()
	assertCalls(t, calls, []string{http.MethodGet + " /api/v3/projects/owner%2Frepo/review/7/changed_files"})
}

// TestGetCodeReviewChangedFiles_ZipEntryShapes pins the other zip shapes the
// parser accepts: a multi-file git patch in one entry, a bare hunk keyed by
// the entry name, and a raw payload without diff markers.
func TestGetCodeReviewChangedFiles_ZipEntryShapes(t *testing.T) {
	multi := "diff --git a/a.txt b/a.txt\n" +
		"--- a/a.txt\n" +
		"+++ b/a.txt\n" +
		"@@ -1 +1 @@\n" +
		"-old\n" +
		"+new\n" +
		"diff --git a/b.txt b/b.txt\n" +
		"deleted file mode 100644\n" +
		"--- a/b.txt\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-gone\n"
	archive := buildZipBytes(t,
		zipTestEntry{name: "all.patch", body: multi},
		zipTestEntry{name: "notes.txt", body: "@@ -1 +1 @@\n-old\n+new\n"},
		zipTestEntry{name: "assets/logo.bin", body: "raw-bytes"},
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(archive)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	files, err := p.GetCodeReviewChangedFiles(context.Background(), "owner", "repo", 7)
	if err != nil {
		t.Fatalf("GetCodeReviewChangedFiles: %v", err)
	}
	if len(files) != 4 {
		t.Fatalf("got %d changed files, want 4: %+v", len(files), files)
	}
	if files[0].NewPath != "a.txt" || files[0].Additions != 1 || files[0].Deletions != 1 {
		t.Errorf("multi[0] = %+v", files[0])
	}
	if files[1].OldPath != "b.txt" || !files[1].IsDeleted {
		t.Errorf("multi[1] = %+v", files[1])
	}
	if files[2].NewPath != "notes.txt" || files[2].Additions != 1 || files[2].Deletions != 1 {
		t.Errorf("bare hunk entry = %+v", files[2])
	}
	if files[3].NewPath != "assets/logo.bin" || files[3].Diff != "raw-bytes" {
		t.Errorf("raw entry = %+v", files[3])
	}
}

// TestGetCodeReviewChangedFiles_JSONBodyFailsLoud keeps the regression sharp:
// the old stub served JSON "[]" and masked the broken JSON decoder; a JSON
// body is not a zip stream and must error rather than silently return none.
func TestGetCodeReviewChangedFiles_JSONBodyFailsLoud(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, err := p.GetCodeReviewChangedFiles(context.Background(), "owner", "repo", 7); err == nil {
		t.Fatal("a JSON body on the zip endpoint must fail, not return an empty slice")
	}
}

// TestGetRepoTree_RecursiveAndPaginated pins issue #243: recursive=true
// walks subdirectories breadth-first, every directory exhausts pagination
// (not just the server-default first page), and entry paths are repo-relative.
func TestGetRepoTree_RecursiveAndPaginated(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/projects/owner/repo/repository/tree" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		dir, page := q.Get("path"), q.Get("page")
		mu.Lock()
		queries = append(queries, fmt.Sprintf("%s|%s|%s", dir, page, q.Get("per_page")))
		mu.Unlock()
		payload := []map[string]any{}
		switch dir {
		case "":
			switch page {
			case "1":
				payload = []map[string]any{{"id": "b1", "name": "README.md", "type": "blob", "mode": "100644"}}
			case "2":
				payload = []map[string]any{{"id": "t1", "name": "src", "type": "tree", "mode": "040000"}}
			}
		case "src":
			if page == "1" {
				payload = []map[string]any{
					{"id": "b2", "name": "main.go", "type": "blob", "mode": "100644"},
					{"id": "t2", "name": "sub", "type": "tree", "mode": "040000"},
				}
			}
		case "src/sub":
			if page == "1" {
				payload = []map[string]any{{"id": "b3", "name": "deep.go", "type": "blob", "mode": "100644"}}
			}
		}
		writeJSON(w, payload)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	nodes, err := p.GetRepoTree(context.Background(), "owner", "repo", "", "main", true)
	if err != nil {
		t.Fatalf("GetRepoTree: %v", err)
	}
	var got []string
	for _, n := range nodes {
		got = append(got, n.Type+":"+n.Path)
	}
	want := []string{
		"blob:README.md",
		"tree:src",
		"blob:src/main.go",
		"tree:src/sub",
		"blob:src/sub/deep.go",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("recursive tree = %v, want %v", got, want)
	}

	mu.Lock()
	defer mu.Unlock()
	wantQueries := []string{
		"|1|100", "|2|100", "|3|100", // root pages until empty
		"src|1|100", "src|2|100",
		"src/sub|1|100", "src/sub|2|100",
	}
	if strings.Join(queries, ",") != strings.Join(wantQueries, ",") {
		t.Fatalf("tree queries = %v, want %v", queries, wantQueries)
	}
}

// TestGetRepoTree_NonRecursivePaginatesOnlyRequestedDir pins the single-level
// mode: it paginates the requested directory but never descends into a tree
// entry, and paths stay prefixed by the requested path.
func TestGetRepoTree_NonRecursivePaginatesOnlyRequestedDir(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dir, page := q.Get("path"), q.Get("page")
		mu.Lock()
		queries = append(queries, fmt.Sprintf("%s|%s", dir, page))
		mu.Unlock()
		payload := []map[string]any{}
		if dir == "src" {
			switch page {
			case "1":
				payload = []map[string]any{
					{"id": "b1", "name": "a.go", "type": "blob", "mode": "100644"},
					{"id": "t1", "name": "nested", "type": "tree", "mode": "040000"},
				}
			case "2":
				payload = []map[string]any{{"id": "b2", "name": "b.go", "type": "blob", "mode": "100644"}}
			}
		}
		writeJSON(w, payload)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	nodes, err := p.GetRepoTree(context.Background(), "owner", "repo", "src", "", false)
	if err != nil {
		t.Fatalf("GetRepoTree: %v", err)
	}
	var got []string
	for _, n := range nodes {
		got = append(got, n.Path)
	}
	want := []string{"src/a.go", "src/nested", "src/b.go"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("non-recursive tree = %v, want %v", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	wantQueries := []string{"src|1", "src|2", "src|3"}
	if strings.Join(queries, ",") != strings.Join(wantQueries, ",") {
		t.Fatalf("tree queries = %v, want %v", queries, wantQueries)
	}
}
