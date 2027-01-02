package plg_handler_mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

func TestStreamable(t *testing.T) {
	oldConfig, oldPath := config.Config, env.CONFIG_PATH
	t.Cleanup(func() { config.Config, env.CONFIG_PATH = oldConfig, oldPath })
	config.Config, env.CONFIG_PATH = config.NewConfiguration(), t.TempDir()
	t.Setenv("FILESTASH_SECRET_KEY", "0123456789abcdef")
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	t.Setenv("FILESTASH_MCP_WRITE_VERSION", "1")
	const settings = `{"connections":[{"type":"virtualfs"}],"middleware":{
		"identity_provider":{"type":"openid","params":{}},"attribute_mapping":{"params":{}}}}`
	if err := os.WriteFile(filepath.Join(env.CONFIG_PATH, "config.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.Config.Load(); err != nil {
		t.Fatal(err)
	}
	config.InitSecretDerivate(os.Getenv("FILESTASH_SECRET_KEY"))
	for _, onload := range kernel.Hooks.Get.Onload() {
		onload()
	}
	s := &Server{}
	api, err := s.streamable()
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.NewMiddlewareChain(s.checkOrigin(api), nil)
	server := httptest.NewServer(handler)
	defer server.Close()
	endpoint := server.URL + "/mcp"
	encode := func(key, value string) string {
		encrypted, err := utils.EncryptString(key, value)
		if err != nil {
			t.Fatal(err)
		}
		return encrypted
	}
	// The local driver resolves its password against the original admin config.
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	oldPassword := oldConfig.Get("auth.admin").String()
	oldConfig.Get("auth.admin").Set(string(hash))
	t.Cleanup(func() { oldConfig.Get("auth.admin").Set(oldPassword) })
	dir := t.TempDir()
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "private"), []byte("out of scope"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]string{
		"type": "virtualfs", "filestash_auth": "openid", "timestamp": time.Now().Format(time.RFC3339),
		"specs": fmt.Sprintf(`/docs/ {"type":"local","path":%q,"password":"fixture","writable":"true"}
/other/ {"type":"local","path":%q,"password":"fixture"}`, dir+"/", t.TempDir()+"/"),
	})
	storage := encode(env.SECRET_KEY_DERIVATE_FOR_USER, string(data))
	for _, token := range []string{"", storage, encode(accessKey(server.URL+"/sse"), storage)} {
		r := httptest.NewRequest("POST", endpoint, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), "/oauth-protected-resource/mcp") {
			t.Fatal("expected a resource-specific challenge")
		}
	}
	r := httptest.NewRequest("POST", endpoint, nil)
	r.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("accepted a cross-origin request")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	if err := skills.AddMethods(client); err != nil {
		t.Fatal(err)
	}
	bearer := encode(writeAccessKey(endpoint), storage)
	token := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: bearer})
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: oauth2.NewClient(ctx, token),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	info := session.InitializeResult()
	if session.ID() != "" || info.ProtocolVersion != "2026-07-28" || info.Capabilities.Extensions[skills.ExtensionID] == nil {
		t.Fatal("expected stateless discovery with Skills")
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, ",") != "cat,ls,mkdir,save" {
		t.Fatalf("unexpected tools %v", names)
	}
	call := func(name, path string, args map[string]any, fail bool) string {
		t.Helper()
		args["path"] = path
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError != fail || len(result.Content) == 0 {
			t.Fatalf("%s %s: %v, %v", name, path, result, err)
		}
		return result.Content[0].(*mcp.TextContent).Text
	}
	if !strings.Contains(call("ls", "/", map[string]any{}, false), "docs") {
		t.Fatal("virtual mount missing")
	}
	if got := call("cat", "/docs/missing", map[string]any{}, true); !strings.Contains(got, utils.ErrNotFound.Error()) {
		t.Fatalf("missing file: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "large"), make([]byte, 1<<20+1), 0600); err != nil {
		t.Fatal(err)
	}
	if got := call("cat", "/docs/large", map[string]any{}, true); !strings.Contains(got, "1 MiB") {
		t.Fatalf("oversized file: %q", got)
	}
	call("cat", "/docs/outside/private", map[string]any{}, true)
	call("ls", "/docs/outside/", map[string]any{}, true)
	call("mkdir", "/docs/demo/", map[string]any{}, false)
	const file = "/docs/demo/data.txt"
	call("save", file, map[string]any{"content": "first"}, false)
	call("save", file, map[string]any{"content": "second"}, true)
	call("save", file, map[string]any{"overwrite": true}, true)
	if call("cat", file, map[string]any{}, false) != "first" {
		t.Fatal("existing file was overwritten")
	}
	call("save", file, map[string]any{"content": "c2Vjb25k", "base64": true, "overwrite": true}, false)
	if call("cat", file, map[string]any{}, false) != "second" {
		t.Fatal("update failed")
	}
	for _, p := range []string{"/", "/docs", "/docs/../escape", "/docs/outside/file", "/other/file", "/elsewhere/file", "relative"} {
		call("save", p, map[string]any{"content": "bad", "overwrite": true}, true)
		call("mkdir", p, map[string]any{}, true)
	}

	const browse = "skill://browse-drive/SKILL.md"
	const publish = "skill://publish-artifact/SKILL.md"
	list, err := skills.ListPage(ctx, session, nil, nil)
	if err != nil || len(list.Skills) != 2 {
		t.Fatalf("unexpected skills: %v, %v", list, err)
	}
	for _, uri := range []string{browse, publish} {
		entry, err := skills.Get(ctx, session, &skills.GetSkillParams{URI: uri})
		if err != nil {
			t.Fatal(err)
		}
		resource, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil || len(resource.Contents) != 1 {
			t.Fatalf("cannot load skill: %v", err)
		}
		if err := skills.VerifySkillMD(entry.Skill, []byte(resource.Contents[0].Text)); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("FILESTASH_MCP_WRITE_VERSION", "2")
	if _, err := session.ListTools(ctx, nil); err == nil {
		t.Fatal("old write grant survived revocation")
	}
	readToken := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: encode(accessKey(endpoint), storage)})
	reader, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: oauth2.NewClient(ctx, readToken)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tools, err = reader.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 2 {
		t.Fatal("read-only grant should expose only read tools")
	}
	list, err = skills.ListPage(ctx, reader, nil, nil)
	if err != nil || len(list.Skills) != 1 || list.Skills[0].URI != browse {
		t.Fatal("read-only skill catalog should contain only browse-drive")
	}
	resources, err := reader.ListResources(ctx, nil)
	if err != nil || len(resources.Resources) != 1 || resources.Resources[0].URI != browse {
		t.Fatal("read-only resources should contain only browse-drive")
	}
	if _, err := skills.Get(ctx, reader, &skills.GetSkillParams{URI: publish}); err == nil {
		t.Fatal("read-only grant retrieved publishing metadata")
	}
	if _, err := reader.ReadResource(ctx, &mcp.ReadResourceParams{URI: publish}); err == nil {
		t.Fatal("read-only grant retrieved publishing instructions")
	}
	if res, err := reader.CallTool(ctx, &mcp.CallToolParams{Name: "save", Arguments: map[string]any{"path": file, "content": "bad", "overwrite": true}}); err == nil && !res.IsError {
		t.Fatal("read-only grant wrote a file")
	}
}
