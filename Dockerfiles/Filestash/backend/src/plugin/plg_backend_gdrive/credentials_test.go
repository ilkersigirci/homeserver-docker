package plg_backend_gdrive

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"golang.org/x/oauth2"
)

func TestDriveCredentials(t *testing.T) {
	const secret = "test-google-client-secret"
	t.Setenv("FILESTASH_GDRIVE_CLIENT_ID", "test-client")
	t.Setenv("FILESTASH_GDRIVE_CLIENT_SECRET", secret)
	config.Config.Get("general.host").Set("drive.test")
	b, err := (GDrive{}).Init(map[string]string{"refresh": "test-refresh-token"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := b.(GDrive).Config; cfg.ClientID != "test-client" || cfg.ClientSecret != secret {
		t.Fatal("missing Google credentials")
	}
	view, err := config.Config.MarshalJSON()
	if err != nil || bytes.Contains(view, []byte(secret)) || bytes.Contains(view, []byte("test-refresh-token")) {
		t.Fatal("Google credentials disclosed in admin settings")
	}
}

func TestMappedTokenReuse(t *testing.T) {
	t.Cleanup(func() {
		mappedAccount.Once = sync.Once{}
		mappedAccount.source = nil
	})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":"%s-access","token_type":"Bearer","expires_in":3600}`, r.FormValue("refresh_token"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+r.URL.Path[1:]+"-access" {
			t.Error("reused a token for another account")
		}
	}))
	defer server.Close()
	t.Setenv("FILESTASH_GDRIVE_REFRESH_TOKEN", "mapped")
	cfg := &oauth2.Config{ClientID: "test", Endpoint: oauth2.Endpoint{TokenURL: server.URL + "/token"}}
	for _, account := range []string{"mapped", "other", "mapped"} {
		ctx, cancel := context.WithCancel(t.Context())
		client := driveClient(ctx, cfg, &oauth2.Token{RefreshToken: account})
		res, err := client.Get(server.URL + "/" + account)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	if calls.Load() != 2 {
		t.Fatalf("wanted one refresh per account, got %d", calls.Load())
	}
}
