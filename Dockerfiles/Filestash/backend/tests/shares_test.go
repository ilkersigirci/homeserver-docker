package plg_application_shares

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
)

func TestAdminShares(t *testing.T) {
	all, del := common.ShareAll, common.ShareDelete
	t.Cleanup(func() { common.ShareAll, common.ShareDelete = all, del })
	t.Setenv("FILESTASH_PROTECTED_SHARES", "reader publisher")
	password := "private-hash"
	common.ShareAll = func() ([]common.Share, error) {
		return []common.Share{
			{Id: "reader", Path: "/site/", CanRead: true},
			{Id: "test", Path: "/test", Auth: "private-token", Password: &password, CanUpload: true},
		}, nil
	}
	var deleted string
	common.ShareDelete = func(id string) error { deleted = id; return nil }

	router := mux.NewRouter()
	if err := routes(router); err != nil {
		t.Fatal(err)
	}
	request := func(method, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/admin/api/shares", strings.NewReader(body))
		r.Header.Set("X-Requested-With", "XmlHttpRequest")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if request("GET", "", "").Code != 403 {
		t.Fatal("admin setup must not expose shares")
	}
	config.Config.Get("auth.admin").Set("configured")
	config.InitSecretDerivate("0123456789abcdef")
	if request("GET", "", "").Code != 403 || request("DELETE", `{"id":"test"}`, "").Code != 403 {
		t.Fatal("anonymous share admin access")
	}
	b, _ := json.Marshal(common.NewAdminToken())
	token, err := common.EncryptString(env.SECRET_KEY_DERIVATE_FOR_ADMIN, string(b))
	if err != nil {
		t.Fatal(err)
	}
	w := request("GET", "", token)
	var got struct{ Results []link }
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
		strings.Contains(w.Body.String(), "private-") || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		len(got.Results) != 2 || !got.Results[0].Managed || !got.Results[1].HasPassword || !got.Results[1].CanUpload {
		t.Fatal("unexpected response or credentials exposed")
	}
	if request("DELETE", `{"id":"publisher"}`, token).Code != 403 ||
		request("DELETE", `{"id":true}`, token).Code < 400 || deleted != "" {
		t.Fatal("invalid or managed link deletion")
	}
	if request("DELETE", `{"id":"test"}`, token).Code != 200 || deleted != "test" {
		t.Fatal("expected to revoke just the selected link")
	}
}
