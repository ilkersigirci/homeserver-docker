package plg_handler_mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"golang.org/x/oauth2"
)

func registerClient(t *testing.T, redirects ...any) string {
	t.Helper()
	config.InitSecretDerivate("0123456789abcdef")
	s := &Server{}
	w := httptest.NewRecorder()
	app := &core.App{Body: map[string]any{"redirect_uris": redirects}}
	s.RegisterHandler(app, w, httptest.NewRequest("POST", "/mcp/register", nil))
	var body struct {
		ID string `json:"client_id"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.ID == "" {
		t.Fatal("client registration failed")
	}
	return body.ID
}

func TestCodeExchange(t *testing.T) {
	t.Setenv("FILESTASH_MCP_WRITE_VERSION", "1")
	for _, endpoint := range []string{"/sse", "/mcp"} {
		t.Run(endpoint, func(t *testing.T) { testCodeExchange(t, endpoint) })
	}
}

func testCodeExchange(t *testing.T, endpoint string) {
	s := &Server{}
	verifier := oauth2.GenerateVerifier()
	const redirect = "https://client.example/callback?a=one&b=two"
	client := registerClient(t, redirect)
	resource := s.resource(httptest.NewRequest("GET", endpoint, nil))
	params := url.Values{
		"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "resource": {resource},
		"state": {"one+two&three"}, "code_challenge_method": {"S256"},
		"code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)},
	}
	w := httptest.NewRecorder()
	s.AuthorizeHandler(nil, w, httptest.NewRequest("GET", "/mcp/authorize?"+params.Encode(), nil))
	location, err := w.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	// The mapped login carries the callback as a single next parameter.
	next := location.Query().Get("next")
	if location.Path != "/api/session/auth/" || location.Query().Get("label") != "MCP" || !strings.HasPrefix(next, "/api/mcp?") {
		t.Fatalf("missing callback in %s", location)
	}
	w = httptest.NewRecorder()
	storage, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, "drive-session")
	if err != nil {
		t.Fatal(err)
	}
	app := &core.App{Authorization: storage, Session: map[string]string{"type": "virtualfs"}}
	s.CallbackHandler(app, w, httptest.NewRequest("GET", next, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "client.example") ||
		strings.Contains(w.Body.String(), "overwrite") != (endpoint == "/mcp") ||
		strings.Contains(w.Body.String(), app.Authorization) || strings.Contains(w.Body.String(), "code=") {
		t.Fatal("invalid consent page")
	}
	consent := func(site, decision string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", next+"&consent=allow", strings.NewReader("consent="+decision))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		s.CallbackHandler(app, w, req)
		return w
	}
	if consent("cross-site", "allow").Code != 403 {
		t.Fatal("accepted cross-origin consent")
	}
	denied, err := consent("same-origin", "deny").Result().Location()
	if err != nil || denied.Query().Get("error") != "access_denied" || denied.Query().Has("code") ||
		denied.Query().Get("state") != params.Get("state") {
		t.Fatal("invalid denial")
	}
	choice, key := "allow", accessKey(resource)
	if endpoint == "/mcp" {
		choice, key = "write", writeAccessKey(resource)
	} else if rejected, err := consent("same-origin", "write").Result().Location(); err != nil || rejected.Query().Has("code") {
		t.Fatal("SSE allowed write consent")
	}
	u, err := consent("same-origin", choice).Result().Location()
	if err != nil || u.Query().Get("state") != params.Get("state") || u.Query().Get("b") != "two" ||
		u.Query().Get("iss")+endpoint != resource || !u.Query().Has("code") {
		t.Fatal("lost issuer, code, state or redirect query")
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {u.Query().Get("code")},
		"client_id": {client}, "redirect_uri": {redirect}, "resource": {resource}, "code_verifier": {verifier},
	}
	exchange := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/mcp/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.TokenHandler(nil, w, req)
		return w
	}
	for key, bad := range map[string]string{"resource": "https://other.example/sse", "client_id": "other", "redirect_uri": "https://other.example", "code_verifier": oauth2.GenerateVerifier()} {
		original := form.Get(key)
		form.Set(key, bad)
		if exchange().Code != 400 {
			t.Fatalf("accepted wrong %s", key)
		}
		form.Set(key, original)
	}
	if endpoint == "/mcp" {
		form.Del("resource")
		if exchange().Code != 400 {
			t.Fatal("stateless grant exchanged without its resource")
		}
		form.Set("resource", resource)
	}
	// One winner even for overlapping requests.
	result := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { result <- exchange() }()
	}
	first, second := <-result, <-result
	if second.Code == 200 {
		first, second = second, first
	}
	var body map[string]string
	if first.Code != 200 || second.Code != 400 || first.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(first.Body.Bytes(), &body) != nil || body["access_token"] == app.Authorization {
		t.Fatal("expected exactly one successful exchange")
	}
	bearer := body["access_token"]
	if token, err := utils.DecryptString(key, bearer); err != nil || token != storage {
		t.Fatal("MCP could not restore the storage session")
	}
	if _, err := utils.DecryptString(env.SECRET_KEY_DERIVATE_FOR_USER, bearer); err == nil {
		t.Fatal("MCP bearer usable as a browser session")
	}
	if _, err := utils.DecryptString(accessKey("https://other.example/sse"), bearer); err == nil {
		t.Fatal("MCP bearer valid for another resource")
	}
}

func TestCallbackPolicy(t *testing.T) {
	const resource = "https://drive.example/sse"
	client := registerClient(t, "https://client.example/cb", "http://127.0.0.1/cb", "http://[::1]:9000/cb")
	q := url.Values{"client_id": {client}, "code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier())}}
	for _, value := range []string{"https://client.example/cb", "http://127.0.0.1:9000/cb", "http://[::1]/cb"} {
		q.Set("redirect_uri", value)
		if _, err := callbackURL(q, resource); err != nil {
			t.Fatalf("refused %s", value)
		}
	}
	for key, bad := range map[string]string{"resource": "https://other.example", "client_id": "unknown", "code_challenge_method": "plain", "code_challenge": "", "redirect_uri": "https://client.example/other"} {
		original := q.Get(key)
		q.Set(key, bad)
		if _, err := callbackURL(q, resource); err == nil {
			t.Fatalf("accepted invalid %s", key)
		}
		q.Set(key, original)
	}
	for _, bad := range [][]any{nil, {1}, {"https://user@client.example/"}, {"http://client.example/"}, {"https://client.example/#hash"}, {"https://client.example/?code=invalid"}} {
		if _, err := register(bad); err == nil {
			t.Fatalf("registered invalid callbacks %v", bad)
		}
	}
}

func TestMessages(t *testing.T) {
	s := &Server{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	send := func(tokens ...string) int {
		r := httptest.NewRequestWithContext(ctx, "POST", "/messages?sessionId=one", strings.NewReader(`{"method":"ping"}`))
		for _, token := range tokens {
			r.Header.Add("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.messageHandler(nil, w, r)
		return w.Code
	}
	if send("") != 401 || send("unknown") != 404 {
		t.Fatal("missing credentials and a lost stream need different responses")
	}
	done := make(chan struct{})
	client := s.newSession("one", "owner", done)
	if send("other") != 401 || send("owner", "other") != 401 {
		t.Fatal("message crossed sessions")
	}
	delivered := make(chan int, 1)
	go func() { delivered <- send("owner") }()
	select {
	case req := <-client.Chan:
		if req.Method != "ping" || <-delivered != 202 {
			t.Fatal("message delivery failed")
		}
	case <-ctx.Done():
		t.Fatal("message blocked")
	}
	close(done)
	if send("owner") != 410 {
		t.Fatal("message waited on a disconnected client")
	}
}
