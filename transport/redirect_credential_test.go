package transport

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redirectProbe 记录重定向目标收到的请求头。
type redirectProbe struct {
	mu      sync.Mutex
	auth    string
	private string
	calls   int
}

func (p *redirectProbe) record(r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.auth = r.Header.Get("Authorization")
	p.private = r.Header.Get("PRIVATE-TOKEN")
}

func (p *redirectProbe) snapshot() (string, string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.auth, p.private, p.calls
}

// TestClient_CrossHostRedirect_DoesNotLeakCredentials 跨 host 重定向**不得**带走凭据。
//
// 回归背景(P0,凭据外泄到平台侧可控的第三方主机):
// 认证是在 RoundTripper **内部**施加的(每一跳都重新加一次),
// 而 Go 的 net/http 只对"请求头已存在"的情况做跨 host 剥离
// (Authorization / Cookie / Www-Authenticate / Cookie2)
// ⇒ 平台 302 到第三方主机时,令牌会跟着走。
// 而 PRIVATE-TOKEN 这类**非标准头 Go 本来就不剥**。
//
// 实测形态:GitLab 的 archive 端点 302 到对象存储 ⇒ 目标主机收到 PRIVATE-TOKEN。
//
// 这条用例是**反向验证**:把 applyAuthFor 里的跨 host 拦截去掉,本用例变红。
func TestClient_CrossHostRedirect_DoesNotLeakCredentials(t *testing.T) {
	probe := &redirectProbe{}

	// 目标主机(与源主机不同端口 ⇒ 不同 host)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()

	// 源主机:302 → 目标主机
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/cdn/blob", http.StatusFound)
	}))
	defer source.Close()

	c := NewClient(source.URL, BearerToken{Token: "SUPER-SECRET-TOKEN"})
	// 真实链路:http.Client + 本 transport 的 RoundTripper(与 SDKHTTPClient 交给
	// 平台 SDK 的形状一致)—— transport.Client.Do 自己不跟随重定向,走那条路测不到。
	httpCli := &http.Client{Transport: c.NewRetryingRoundTripper()}

	req, err := http.NewRequest(http.MethodGet, source.URL+"/api/resource", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	auth, private, calls := probe.snapshot()
	require.Equal(t, 1, calls, "重定向应被跟随一次")
	assert.Empty(t, auth, "跨 host 重定向不得带走 Authorization(令牌会落到平台侧可控的主机)")
	assert.Empty(t, private, "跨 host 重定向不得带走 PRIVATE-TOKEN")
}

// TestClient_CrossHostRedirect_PrivateTokenNotLeaked PRIVATE-TOKEN 同样不能外泄。
func TestClient_CrossHostRedirect_PrivateTokenNotLeaked(t *testing.T) {
	probe := &redirectProbe{}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/x", http.StatusFound)
	}))
	defer source.Close()

	c := NewClient(source.URL, PrivateToken{Token: "GLPAT-SUPER-SECRET"})
	httpCli := &http.Client{Transport: c.NewRetryingRoundTripper()}

	req, err := http.NewRequest(http.MethodGet, source.URL+"/projects/o/r/repository/archive.tar.gz", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	auth, private, _ := probe.snapshot()
	assert.Empty(t, private, "PRIVATE-TOKEN 不得随跨 host 重定向外泄")
	assert.Empty(t, auth)
}

// TestClient_SameHostRedirect_KeepsCredentials 同 host 重定向**要**继续带凭据。
//
// 否则会把正常 API 的 302(如 http→https、路径改写)也打断。
func TestClient_SameHostRedirect_KeepsCredentials(t *testing.T) {
	probe := &redirectProbe{}

	var mux http.ServeMux
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	c := NewClient(srv.URL, BearerToken{Token: "TOKEN-OK"})
	httpCli := &http.Client{Transport: c.NewRetryingRoundTripper()}

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/start", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	auth, _, calls := probe.snapshot()
	require.Equal(t, 1, calls)
	assert.True(t, strings.Contains(auth, "TOKEN-OK"),
		"同 host 重定向必须继续带凭据(实际=%q)", auth)
}

// TestStripSensitiveHeaders 敏感头删除要覆盖非标准头。
//
// StripSensitiveHeaders 的宿主判据是**链头 vs 目标**(issue #127 起与
// CrossHostRedirect 同判据)⇒ 直接调用需构造跨 host 重定向语境:
// Response 挂一条链头在 origin.example 的链,目标在 example.com。
func TestStripSensitiveHeaders(t *testing.T) {
	origin, err := http.NewRequest(http.MethodGet, "https://origin.example/start", nil)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, "https://example.com/x", nil)
	require.NoError(t, err)
	req.Response = &http.Response{Request: origin}
	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("PRIVATE-TOKEN", "y")
	req.Header.Set("X-Auth-Token", "z")
	req.Header.Set("X-Api-Key", "k")
	req.Header.Set("X-Request-Id", "keep-me")

	StripSensitiveHeaders(req)

	assert.Empty(t, req.Header.Get("Authorization"))
	assert.Empty(t, req.Header.Get("PRIVATE-TOKEN"))
	assert.Empty(t, req.Header.Get("X-Auth-Token"))
	assert.Empty(t, req.Header.Get("X-Api-Key"))
	assert.Equal(t, "keep-me", req.Header.Get("X-Request-Id"), "非敏感头必须保留")

	// 非跨 host(无重定向语境,链头==目标)必须整单 no-op——同 host 正常
	// 跳转的凭据不能被误剥。
	same, err := http.NewRequest(http.MethodGet, "https://example.com/x", nil)
	require.NoError(t, err)
	same.Header.Set("PRIVATE-TOKEN", "keep")
	StripSensitiveHeaders(same)
	assert.Equal(t, "keep", same.Header.Get("PRIVATE-TOKEN"), "非重定向请求不得剥凭据")
}

// TestClient_CrossHostRedirect_QueryTokenNotLeaked 跨 host 重定向时
// **URL query 里的凭据**也不得外泄。
//
// 回归背景(P0):有一类平台 SDK 把令牌放在 query 而不是请求头
// (go-gitee 的 tokenTransport 每跳都 `q.Set("access_token", token)`,
// 且它包在 http.Client 的 Transport **外层**)⇒ 平台 302 到 CDN 时
// 令牌跟着 query 一起发给第三方主机。
//
// Go 的自动剥除只覆盖标准头 ⇒ 头部的保护对这种 SDK 无效。
func TestClient_CrossHostRedirect_QueryTokenNotLeaked(t *testing.T) {
	var seenQuery string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{}`))
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/x", http.StatusFound)
	}))
	defer source.Close()

	c := NewClient(source.URL, BearerToken{Token: "TOKEN"})
	// 模拟 SDK 的 tokenTransport:它在 http.Client 的 Transport **外层**,
	// 每跳重新把令牌塞进 query ⇒ 剥除必须发生在这一层**之内**。
	outer := http.RoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		q := r2.URL.Query()
		q.Set("access_token", "SUPER-SECRET")
		r2.URL.RawQuery = q.Encode()
		return c.NewRetryingRoundTripper().RoundTrip(r2)
	}))
	httpCli := &http.Client{Transport: outer}

	req, err := http.NewRequest(http.MethodGet, source.URL+"/x", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.NotContains(t, seenQuery, "SUPER-SECRET",
		"access_token 不得随跨 host 重定向外泄(实际 query=%q)", seenQuery)
}

// TestStripSensitiveQueryParams 只剥凭据参数,普通参数要留着。
func TestStripSensitiveQueryParams(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.com/x?access_token=SECRET&page=2&ref=main", nil)
	require.NoError(t, err)

	StripSensitiveQueryParams(req)

	q := req.URL.Query()
	assert.False(t, q.Has("access_token"), "access_token 必须被剥掉")
	assert.Equal(t, "2", q.Get("page"), "非凭据参数必须保留")
	assert.Equal(t, "main", q.Get("ref"), "非凭据参数必须保留")
}

// TestStripSensitiveQueryParams_StripsPasswordSecret 双向补齐的 strip 侧。
//
// 词表合并背景:合并前 password/secret 是 redact 词表独有项,strip 面缺席 ⇒
// 口令参数会随跨 host 重定向外泄给第三方主机。两份词表已合并为
// sensitiveQueryParams 15 项超集(strip/redact 共用单一真源)。
func TestStripSensitiveQueryParams_StripsPasswordSecret(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.com/x?password=PW&secret=SEC&page=2", nil)
	require.NoError(t, err)

	StripSensitiveQueryParams(req)

	q := req.URL.Query()
	assert.False(t, q.Has("password"), "password 必须被剥掉(原 redact 独有项)")
	assert.False(t, q.Has("secret"), "secret 必须被剥掉(原 redact 独有项)")
	assert.Equal(t, "2", q.Get("page"), "非凭据参数必须保留")
}

// TestStripSensitiveQueryParams_SpellVariantKeys 驼峰 / kebab / 大小写写法与
// snake_case 同属凭据键(concurrency#576 起由 httpx.StripSensitiveQueryParamsWith
// 归一:去 '_'/'-' + 大小写折叠,本仓词表是其超集 ⇒ 经委托线被动受益)。
func TestStripSensitiveQueryParams_SpellVariantKeys(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet,
		"https://example.com/x?AccessToken=SECRET&private-token=SECRET&ApiKey=SECRET&page=2", nil)
	require.NoError(t, err)

	StripSensitiveQueryParams(req)

	assert.NotContains(t, req.URL.RawQuery, "SECRET", "凭据的驼峰/kebab 写法必须被剥掉(实际 query=%q)", req.URL.RawQuery)
	q := req.URL.Query()
	assert.Equal(t, "2", q.Get("page"), "非凭据参数必须保留")
}

// TestSameHostRedirect_KeepsQueryToken 同 host 重定向**要**继续带 query 凭据。
//
// 否则会把正常 API 的 302(改路径、http→https)也打断。
func TestSameHostRedirect_KeepsQueryToken(t *testing.T) {
	var seenQuery string
	var mux http.ServeMux
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	c := NewClient(srv.URL, BearerToken{Token: "TOKEN"})
	outer := http.RoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		q := r2.URL.Query()
		q.Set("access_token", "KEEP-ME")
		r2.URL.RawQuery = q.Encode()
		return c.NewRetryingRoundTripper().RoundTrip(r2)
	}))
	httpCli := &http.Client{Transport: outer}

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/start", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Contains(t, seenQuery, "KEEP-ME",
		"同 host 重定向必须继续带 query 凭据(实际 query=%q)", seenQuery)
}

// TestClient_MultiHopRedirect_NoCredentialResurrection 多跳重定向链**不得**
// 在第二跳把令牌「复活」(issue #65,P0 回归)。
//
// 链形:平台 P → 第三方 E/hop1 → E/hop2(第三方侧同域再跳——http→https
// 升级、S3 尾斜杠 301、签名 URL 重发都是现实形态)。
//
// 修复前:剥凭据判据只比紧邻上一跳,第二跳「与上一跳同 host」被判定
// 为非跨 host ⇒ applyAuth 把平台令牌重新施加到 E/hop2 的请求上
// (hop1 剥过一次也拦不住 RoundTripper 的逐跳重施加)。
// 同时模拟 go-gitee 形态的 query 令牌 SDK(外层 tokenTransport 每跳
// 重塞 access_token),验证剥除发生在该层之内、两跳全部生效。
func TestClient_MultiHopRedirect_NoCredentialResurrection(t *testing.T) {
	var mu sync.Mutex
	type hopSeen struct {
		auth, private, query string
		calls                int
	}
	seen := map[string]hopSeen{} // path → 该跳收到的凭据头

	record := func(name string, r *http.Request) {
		mu.Lock()
		seen[name] = hopSeen{
			auth:    r.Header.Get("Authorization"),
			private: r.Header.Get("PRIVATE-TOKEN"),
			query:   r.URL.RawQuery,
			calls:   1,
		}
		mu.Unlock()
	}

	// 第三方主机:hop1 302 → 同 host 的 hop2;hop2 终点。
	target := http.NewServeMux()
	target.HandleFunc("/hop1", func(w http.ResponseWriter, r *http.Request) {
		record("hop1", r)
		http.Redirect(w, r, "/hop2", http.StatusFound)
	})
	target.HandleFunc("/hop2", func(w http.ResponseWriter, r *http.Request) {
		record("hop2", r)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	third := httptest.NewServer(target)
	defer third.Close()

	// 平台主机:302 → 第三方 hop1。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, third.URL+"/hop1", http.StatusFound)
	}))
	defer source.Close()

	c := NewClient(source.URL, nil)
	// 认证同时带 Authorization + PRIVATE-TOKEN 两种形态:RoundTripper 内的
	// applyAuth 每跳都会重施加非标准头(Go 只剥 Authorization 家族),
	// 正是链形回灌的通道。
	c.auth = AuthFunc(func(req *http.Request) {
		BearerToken{Token: "BEARER-SECRET"}.Apply(req)
		PrivateToken{Token: "PRIVATE-SECRET"}.Apply(req)
	})
	// 外层 tokenTransport(每跳重塞 query 令牌,go-gitee 形态)。
	outer := http.RoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		q := r2.URL.Query()
		q.Set("access_token", "QUERY-SECRET")
		r2.URL.RawQuery = q.Encode()
		return c.NewRetryingRoundTripper().RoundTrip(r2)
	}))
	httpCli := &http.Client{Transport: outer}

	req, err := http.NewRequest(http.MethodGet, source.URL+"/start?access_token=QUERY-SECRET", nil)
	require.NoError(t, err)
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	mu.Lock()
	hop1, hop2 := seen["hop1"], seen["hop2"]
	mu.Unlock()
	require.Equal(t, 1, hop1.calls, "hop1 应恰好到达一次")
	require.Equal(t, 1, hop2.calls, "hop2 应恰好到达一次")
	assert.Empty(t, hop1.auth, "第一跳(跨 host)不得带 Authorization")
	assert.Empty(t, hop1.private, "第一跳(跨 host)不得带 PRIVATE-TOKEN")
	assert.NotContains(t, hop1.query, "QUERY-SECRET", "第一跳(跨 host)不得带 query 令牌")
	assert.Empty(t, hop2.auth, "第二跳(第三方同域再跳)不得复活 Authorization")
	assert.Empty(t, hop2.private, "第二跳(第三方同域再跳)不得复活 PRIVATE-TOKEN")
	assert.NotContains(t, hop2.query, "QUERY-SECRET", "第二跳(第三方同域再跳)不得复活 query 令牌")
}

// TestOriginRedirectHost_WalksChain OriginRedirectHost 回溯到链头。
func TestOriginRedirectHost_WalksChain(t *testing.T) {
	// 无 Response ⇒ 非重定向跳,返回自身 host。
	r0, err := http.NewRequest(http.MethodGet, "http://origin.example/x", nil)
	require.NoError(t, err)
	assert.Equal(t, "origin.example", OriginRedirectHost(r0))
	assert.False(t, CrossHostRedirect(r0))

	// 两跳链:hop2 的链头是 origin,hop1 的链头也是 origin。
	r1, err := http.NewRequest(http.MethodGet, "http://third.example/hop1", nil)
	require.NoError(t, err)
	r1.Response = &http.Response{Request: r0}
	r2, err := http.NewRequest(http.MethodGet, "http://third.example/hop2", nil)
	require.NoError(t, err)
	r2.Response = &http.Response{Request: r1}

	assert.Equal(t, "origin.example", OriginRedirectHost(r1))
	assert.Equal(t, "origin.example", OriginRedirectHost(r2))
	assert.True(t, CrossHostRedirect(r1), "origin→third 是跨 host")
	assert.True(t, CrossHostRedirect(r2), "third→third 但链头是 origin ⇒ 仍跨 host(修复点)")
}

// TestRedactURL_MasksUserInfo URL 里的 userinfo 密码不能进日志。
//
// 回归背景(P2,当前不可达但形状危险):`redactURL` 只处理 query ⇒
// `https://user:pass@host/` 的密码会原样进日志。仓内构造带 userinfo 的 URL 的
// 只有 `auth/credential.BuildAuthURL`(暂无调用点)⇒ 这是"改一行就会泄漏"的形状。
func TestRedactURL_MasksUserInfo(t *testing.T) {
	u, err := http.NewRequest(http.MethodGet, "https://user:SECRET-PASS@host/path", nil)
	require.NoError(t, err)
	got := redactURL(*u.URL)
	assert.NotContains(t, got, "SECRET-PASS", "userinfo 里的密码必须被脱敏")
	assert.Contains(t, got, "host", "host 要保留")
}

// TestRedactURL_MasksJwtSession 双向补齐的 redact 侧。
//
// 词表合并背景:合并前 jwt/session 是 strip 词表独有项,redact 面缺席 ⇒
// 会明文进日志与错误信息(→ 响应体)。两份词表已合并为
// sensitiveQueryParams 15 项超集(strip/redact 共用单一真源)。
func TestRedactURL_MasksJwtSession(t *testing.T) {
	for _, param := range []string{"jwt", "session"} {
		req, err := http.NewRequest(http.MethodGet, "https://api.example.com/v1/me?"+param+"=SUPER-SECRET&page=2", nil)
		require.NoError(t, err)

		got := redactURL(*req.URL)
		assert.NotContains(t, got, "SUPER-SECRET", "%s 不得明文进日志(实际 URL=%q)", param, got)
		// q.Encode() 会把 * 转义成 %2A ⇒ 解析后比对掩码值,不比对字节形态。
		parsed, err := url.Parse(got)
		require.NoError(t, err)
		assert.Equal(t, "***", parsed.Query().Get(param), "%s 必须被掩码(实际 URL=%q)", param, got)
		assert.Equal(t, "2", parsed.Query().Get("page"), "非凭据参数必须保留")
		assert.Contains(t, req.URL.RawQuery, param+"=SUPER-SECRET",
			"原 URL 不得被改动(出站请求仍要带真凭据)")
	}
}

// TestRedactPath_MasksSecretQuery 请求路径里的 query 秘密不能进日志。
//
// 回归背景(P2):`Request.Path` 可以自带 query 串 ⇒ 日志/错误信息里原样打出来。
func TestRedactPath_MasksSecretQuery(t *testing.T) {
	assert.Equal(t, "/api/v1/x", redactPath("/api/v1/x"))
	assert.Equal(t, "/api/v1/x?page=2", redactPath("/api/v1/x?page=2"))
	got := redactPath("/api/v1/x?access_token=SECRET&page=2")
	assert.NotContains(t, got, "SECRET", "query 里的 token 必须被脱敏")
	assert.Contains(t, got, "page=2", "非秘密参数要保留")
}

// TestClient_MultiHopRedirect_InitialHeaderCredentialsNotResurrected
// 「初始请求头」里的凭据同样不得在多跳链上复活(issue #127,#65 的盲区)。
//
// 与 TestClient_MultiHopRedirect_NoCredentialResurrection 的区别:那条链的
// 凭据来自 RT 层逐跳重施加(AuthFunc);这条链的凭据来自**初始请求头**——
// 平台 SDK(go-gitlab/go-gitcode/go-gongfeng)把 Private-Token 等非标准头
// 注入初始请求是常态,而 Go 的重定向实现把**初始请求头快照**逐跳复制到新
// 请求上,六名标准敏感头(Authorization/Cookie 家族)之外的头**每跳无条件
// 复制** ⇒ hop2(第三方同域再跳)上凭据凭空复活。
//
// 修复前:剥头执行层(StripSensitiveHeaders)的宿主判据用**紧邻上一跳**
// (hop2 的上一跳是 hop1,同 host ⇒ no-op),而决定层(CrossHostRedirect)
// 用链头 ⇒ 判定要剥、执行没剥,Private-Token 发往第三方 hop2。
// 修复后:执行层与决定层同判据(链头),两跳全剥。
func TestClient_MultiHopRedirect_InitialHeaderCredentialsNotResurrected(t *testing.T) {
	var mu sync.Mutex
	type hopSeen struct {
		auth, private string
		calls         int
	}
	seen := map[string]hopSeen{}

	record := func(name string, r *http.Request) {
		mu.Lock()
		seen[name] = hopSeen{
			auth:    r.Header.Get("Authorization"),
			private: r.Header.Get("PRIVATE-TOKEN"),
			calls:   1,
		}
		mu.Unlock()
	}

	// 第三方主机:hop1 302 → 同 host 的 hop2;hop2 终点。
	target := http.NewServeMux()
	target.HandleFunc("/hop1", func(w http.ResponseWriter, r *http.Request) {
		record("hop1", r)
		http.Redirect(w, r, "/hop2", http.StatusFound)
	})
	target.HandleFunc("/hop2", func(w http.ResponseWriter, r *http.Request) {
		record("hop2", r)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	third := httptest.NewServer(target)
	defer third.Close()

	// 平台主机:302 → 第三方 hop1。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, third.URL+"/hop1", http.StatusFound)
	}))
	defer source.Close()

	// 无 RT 层凭据(NewClient 第二参 nil)——凭据只来自**初始请求头**,
	// 模拟 SDK 客户端自带 Private-Token 的请求进入本 transport 的形状。
	c := NewClient(source.URL, nil)
	httpCli := &http.Client{Transport: c.NewRetryingRoundTripper()}

	req, err := http.NewRequest(http.MethodGet, source.URL+"/start", nil)
	require.NoError(t, err)
	req.Header.Set("PRIVATE-TOKEN", "INITIAL-SECRET")
	resp, err := httpCli.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	mu.Lock()
	hop1, hop2 := seen["hop1"], seen["hop2"]
	mu.Unlock()
	require.Equal(t, 1, hop1.calls, "hop1 应恰好到达一次")
	require.Equal(t, 1, hop2.calls, "hop2 应恰好到达一次")
	assert.Empty(t, hop1.private, "第一跳(跨 host)不得带走初始请求头的 PRIVATE-TOKEN")
	assert.Empty(t, hop1.auth)
	assert.Empty(t, hop2.private, "第二跳(第三方同域再跳)不得复活初始请求头的 PRIVATE-TOKEN(Go 的初始头快照逐跳复制通道)")
	assert.Empty(t, hop2.auth)
}
