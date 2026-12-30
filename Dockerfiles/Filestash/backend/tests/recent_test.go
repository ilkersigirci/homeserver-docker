package plg_widget_recent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

func TestShortcuts(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.cookie_timeout").Set(30)
	config.Config.Get("middleware.identity_provider.type").Set("openid")
	common.DB_PATH = t.TempDir()
	if err := initDB(); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	router := mux.NewRouter()
	if err := routes(router); err != nil {
		t.Fatal(err)
	}
	request := func(account, root, method, list, path string) []common.File {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{
			"type": "local", "path": root, "timestamp": time.Now().Format(time.RFC3339),
			"filestash_auth": "openid", "filestash_user": "same-name", "filestash_account": account,
		})
		cookie, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, string(payload))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]string{"path": path})
		req := httptest.NewRequest(method, "/api/shortcuts/"+list, strings.NewReader(string(body)))
		req.Header.Set("X-Requested-With", "XmlHttpRequest")
		req.AddCookie(&http.Cookie{Name: "auth", Value: cookie})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if account == "" || strings.Contains(list, "share=") || strings.Contains(path, "..") {
			if w.Code < 400 || w.Code >= 500 {
				t.Fatalf("expected shortcut rejection, got %d", w.Code)
			}
			return nil
		}
		var response struct{ Results []common.File }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("%s %s failed: %d", method, list, w.Code)
		}
		return response.Results
	}
	request("a", "/", "PUT", "starred", "/a/")
	request("a", "/", "PUT", "starred", "/z #1.txt")
	request("a", "/", "DELETE", "starred", "/a/")
	if got := request("a", "/", "GET", "starred", ""); len(got) != 1 || got[0].FPath != "/z #1.txt" {
		t.Fatal("removing one star affected a different path")
	}
	if len(request("b", "/", "GET", "starred", ""))+len(request("a", "/other/", "GET", "starred", "")) != 0 {
		t.Fatal("shortcuts crossed accounts or storage roots")
	}
	request("", "/", "GET", "starred", "")
	request("a", "/", "GET", "starred?share=test", "")
	request("a", "/", "PUT", "starred", "/../test")
	for i := range 101 {
		p := fmt.Sprintf("/%d.txt", i)
		request("a", "/", "PUT", "recent", p)
		request("a", "/", "PUT", "starred", p)
	}
	if len(request("a", "/", "GET", "recent", "")) != 100 || len(request("a", "/", "GET", "starred", "")) != 102 {
		t.Fatal("only history should be trimmed")
	}
}
