package plg_backend_gdrive

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// Filestash initializes a backend per request. Share Google's synchronized
// token source only for this container's configured Drive account. A refresh
// must outlive the request that first initialized it.
var mappedAccount struct {
	sync.Once
	source oauth2.TokenSource
}

func driveClient(ctx context.Context, cfg *oauth2.Config, token *oauth2.Token) *http.Client {
	if token.AccessToken != "" || token.RefreshToken == "" || token.RefreshToken != os.Getenv("FILESTASH_GDRIVE_REFRESH_TOKEN") {
		return cfg.Client(ctx, token)
	}
	mappedAccount.Do(func() {
		refresh := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: 15 * time.Second})
		mappedAccount.source = cfg.TokenSource(refresh, token)
	})
	return oauth2.NewClient(ctx, mappedAccount.source)
}
