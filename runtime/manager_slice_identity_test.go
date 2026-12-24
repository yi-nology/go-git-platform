package runtime_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sliceTokenSource is a slice-backed TokenSource (reflect.Kind == Slice).
type sliceTokenSource []string

func (s sliceTokenSource) Token(context.Context) (string, error) {
	if len(s) == 0 {
		return "", nil
	}
	return s[len(s)-1], nil
}

// TestManager_CacheKey_DistinctSliceTokenSourcesDoNotCollide pins issue #269:
// reflect.Value.UnsafePointer on a Slice returns the first-element pointer, not
// a slice identity, so subslices sharing one backing array used to produce the
// same cache key and share one cached provider (each authenticating with the
// other tenant's token). Slice-valued sources now bypass the cache (safe
// non-sharing direction, like funcs).
func TestManager_CacheKey_DistinctSliceTokenSourcesDoNotCollide(t *testing.T) {
	srv, m := cacheKeyHarness(t)
	backing := []string{"tenant-a", "tenant-b"}

	cfgA := baseCacheCfg(srv.URL)
	cfgA.TokenSource = sliceTokenSource(backing[:1])
	cfgB := baseCacheCfg(srv.URL)
	cfgB.TokenSource = sliceTokenSource(backing[:2])

	p1, err := m.Get(cfgA)
	require.NoError(t, err)
	p2, err := m.Get(cfgB)
	require.NoError(t, err)
	assert.NotSame(t, p1, p2, "subslices sharing a backing array must not share a provider")

	// 旁路方向：切片身份不可判（同一片重复 Get 也不共享），缓存不增长。
	p1again, err := m.Get(cfgA)
	require.NoError(t, err)
	assert.NotSame(t, p1, p1again, "slice-valued sources bypass the cache")
	assert.EqualValues(t, 0, m.Len(), "slice sources must not create cache entries")
}
