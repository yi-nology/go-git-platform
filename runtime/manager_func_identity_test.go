package runtime_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/go-git-platform/provider"
)

// closureTokenSource is a func-kind implementation of provider.TokenSource
// (a named func type with the Token method). Its reflect kind is Func.
type closureTokenSource func(context.Context) (string, error)

func (f closureTokenSource) Token(ctx context.Context) (string, error) { return f(ctx) }

// TestManager_CacheKey_DistinctFuncTokenSourcesDoNotCollide pins the P1 fix:
// reflect.UnsafePointer on a Func returns the code pointer, shared by every
// closure from the same literal — two tenants with different captured
// credentials would otherwise share one cached provider (wrong-principal
// requests). Func sources must get per-value keys instead.
func TestManager_CacheKey_DistinctFuncTokenSourcesDoNotCollide(t *testing.T) {
	srv, m := cacheKeyHarness(t)
	mk := func(cred string) provider.TokenSource {
		return closureTokenSource(func(context.Context) (string, error) { return cred, nil })
	}

	cfgA := baseCacheCfg(srv.URL)
	cfgA.TokenSource = mk("cred-A")
	cfgB := baseCacheCfg(srv.URL)
	cfgB.TokenSource = mk("cred-B")

	a, err := m.Get(cfgA)
	require.NoError(t, err)
	b, err := m.Get(cfgB)
	require.NoError(t, err)
	assert.False(t, a == b, "different closures must not share a provider")

	// Non-comparable func values cannot be judged equal, so even repeating
	// the same closure is a cache miss (safe non-sharing direction).
	a2, err := m.Get(cfgA)
	require.NoError(t, err)
	assert.False(t, a == a2, "func-valued sources must not be shared by identity")
}
