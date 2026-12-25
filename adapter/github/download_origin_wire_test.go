package github_test

// Wire tests for issues #317/#319: the same-origin download exception covers
// GetFileContent's download_url, GetArchive and DownloadReleaseAsset. A target
// same-origin with the configured API base carries the API credential (GHE
// private repos serve those bytes on the GHE host); a cross-origin target
// stays token-less, including when a same-origin hop redirects cross-host.

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetFileContent_SameOriginDownload_CarriesAuth(t *testing.T) {
	var (
		base       string
		mu         sync.Mutex
		rawAuth    string
		rawQueries int
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/contents/big.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"file","name":"big.txt","path":"big.txt","download_url":"` + base + `/raw/big.txt"}`))
	})
	mux.HandleFunc("/raw/big.txt", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rawAuth = r.Header.Get("Authorization")
		rawQueries++
		mu.Unlock()
		_, _ = w.Write([]byte("FILE-BYTES"))
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	content, err := p.GetFileContent(context.Background(), "owner", "repo", "big.txt", "main")
	require.NoError(t, err)
	assert.Equal(t, "FILE-BYTES", content)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, rawQueries, "the same-origin download_url must be fetched exactly once")
	assert.Equal(t, "Bearer test-token", rawAuth, "same-origin download_url must carry the API credential (issue #317)")
}

func TestGetArchive_SameOriginDownload_CarriesAuth(t *testing.T) {
	var (
		base        string
		mu          sync.Mutex
		archiveAuth string
		firstAuth   string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/tarball/main", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		firstAuth = r.Header.Get("Authorization")
		mu.Unlock()
		http.Redirect(w, r, base+"/codeload/ok.tar.gz", http.StatusFound)
	})
	mux.HandleFunc("/codeload/ok.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		archiveAuth = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("TAR-BYTES"))
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	data, err := p.GetArchive(context.Background(), "owner", "repo", "main", "tar.gz")
	require.NoError(t, err)
	assert.Equal(t, "TAR-BYTES", string(data))

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "Bearer test-token", firstAuth, "first hop must carry credentials")
	assert.Equal(t, "Bearer test-token", archiveAuth, "same-origin archive hop must carry the API credential (issue #319)")
}

func TestGetArchive_SameOriginRedirectToCrossHost_StripsAuth(t *testing.T) {
	var (
		base        string
		mu          sync.Mutex
		objectAuth  string
		objectQuery string
	)
	objectStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		objectAuth = r.Header.Get("Authorization")
		objectQuery = r.URL.RawQuery
		mu.Unlock()
		_, _ = w.Write([]byte("TAR-BYTES"))
	}))
	defer objectStore.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/tarball/main", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, base+"/codeload/hop", http.StatusFound)
	})
	mux.HandleFunc("/codeload/hop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, objectStore.URL+"/bucket/archive.tar.gz", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	data, err := p.GetArchive(context.Background(), "owner", "repo", "main", "tarball")
	require.NoError(t, err)
	assert.Equal(t, "TAR-BYTES", string(data))

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, objectAuth, "a cross-host redirect target must not carry Authorization")
	assert.NotContains(t, objectQuery, "token")
}

func TestDownloadReleaseAsset_SameOriginRedirect_CarriesAuth(t *testing.T) {
	var (
		base      string
		mu        sync.Mutex
		hopAuth   string
		firstAuth string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/releases/assets/99", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		firstAuth = r.Header.Get("Authorization")
		mu.Unlock()
		http.Redirect(w, r, base+"/releases/download/asset.bin", http.StatusFound)
	})
	mux.HandleFunc("/releases/download/asset.bin", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hopAuth = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("asset-bytes"))
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	var buf bytes.Buffer
	require.NoError(t, p.DownloadReleaseAsset(context.Background(), "owner", "repo", 99, &buf))
	assert.Equal(t, "asset-bytes", buf.String())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "Bearer test-token", firstAuth, "first hop must carry credentials")
	assert.Equal(t, "Bearer test-token", hopAuth, "same-origin release-asset hop must carry the API credential (issue #319)")
}

func TestDownloadReleaseAsset_SameOriginRedirectToCrossHost_StripsAuth(t *testing.T) {
	var (
		base       string
		mu         sync.Mutex
		hopAuth    string
		objectAuth string
	)
	objectStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		objectAuth = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("asset-bytes"))
	}))
	defer objectStore.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/releases/assets/99", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, base+"/releases/download/hop", http.StatusFound)
	})
	mux.HandleFunc("/releases/download/hop", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hopAuth = r.Header.Get("Authorization")
		mu.Unlock()
		http.Redirect(w, r, objectStore.URL+"/signed/asset.bin", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	var buf bytes.Buffer
	require.NoError(t, p.DownloadReleaseAsset(context.Background(), "owner", "repo", 99, &buf))
	assert.Equal(t, "asset-bytes", buf.String())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "Bearer test-token", hopAuth, "the same-origin hop itself may carry credentials")
	assert.Empty(t, objectAuth, "a same-origin hop redirecting cross-host must strip the credential (issue #319)")
}
