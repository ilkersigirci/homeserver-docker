package plg_tracer_opentelemetry

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/tracer"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestTracePrivacyAndPropagation(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdk.NewTracerProvider(sdk.WithSpanProcessor(recorder))
	defer provider.Shutdown(t.Context())
	p := plugin{provider.Tracer("test")}

	router := mux.NewRouter()
	router.HandleFunc("/api/share/{share}/proof", middleware.NewMiddlewareChain(p.middleware(
		func(app *core.App, w http.ResponseWriter, r *http.Request) {
			parent := tracer.TraceFromContext(app.Context)
			child := p.start(parent, "GetObject", tracer.SpanOptions{
				Service: "S3", Attributes: map[string]string{"s3.key": "private"},
			})
			child.SetError(errors.New("private"))
			child.Close()
			p.start(parent, "GET /private", tracer.SpanOptions{Service: "http"}).Close()
			w.WriteHeader(http.StatusBadGateway)
		}), nil))
	req := httptest.NewRequest("POST", "/api/share/private/proof?code=private", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	router.ServeHTTP(httptest.NewRecorder(), req)

	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("expected one HTTP and one storage span, got %d", len(spans))
	}
	child, server := spans[0], spans[1]
	if server.Name() != "POST /api/share/{share}/proof" || server.SpanKind() != trace.SpanKindServer ||
		server.Parent().SpanID().String() != "00f067aa0ba902b7" || child.Name() != "S3 GetObject" ||
		child.SpanKind() != trace.SpanKindClient || child.Parent().SpanID() != server.SpanContext().SpanID() {
		t.Fatal("incorrect route, span kind or parent")
	}
	for _, s := range spans {
		if s.Status().Code != codes.Error || strings.Contains(fmt.Sprint(s.Name(), s.Attributes(), s.Events(), s.Status()), "private") {
			t.Errorf("missing error status or private data in %s", s.Name())
		}
	}
}

func TestOperationUser(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.cookie_timeout").Set(30)
	payload := fmt.Sprintf(`{"timestamp":%q,"filestash_auth":"openid","filestash_user":"alice","username":"storage"}`, time.Now().Format(time.RFC3339))
	token, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, payload)
	if err != nil {
		t.Fatal(err)
	}
	recorder := tracetest.NewSpanRecorder()
	provider := sdk.NewTracerProvider(sdk.WithSpanProcessor(recorder))
	defer provider.Shutdown(t.Context())
	p := plugin{provider.Tracer("test")}
	for _, shared := range []bool{false, true} {
		router := mux.NewRouter()
		router.HandleFunc("/api/files/ls", middleware.NewMiddlewareChain(func(app *core.App, w http.ResponseWriter, r *http.Request) {
			app.Authorization = token
			if shared {
				app.Share = core.Share{Id: "share", Auth: token}
			}
			app.Session, err = session.FromRequest(r, app)
			if err != nil || app.Session["filestash_user"] != "" {
				t.Fatal("identity must stay outside the storage session")
			}
			p.middleware(func(*core.App, http.ResponseWriter, *http.Request) {})(app, w, r)
		}, nil))
		req := httptest.NewRequest("GET", "/api/files/ls", nil)
		req.Header.Set("X-Forwarded-User", "other")
		req.Header.Set("X-Forwarded-Proto", "sftp")
		req.Header.Set("X-Requested-With", "SdkHttpRequest")
		router.ServeHTTP(httptest.NewRecorder(), req)
		attrs := attribute.NewSet(recorder.Ended()[0].Attributes()...)
		user, ok := attrs.Value("user.name")
		if shared && ok || !shared && user.AsString() != "alice" {
			t.Fatalf("unexpected user attribution for shared=%t", shared)
		}
		recorder.Reset()
	}
}

func TestGatewayRequestIsInternal(t *testing.T) {
	t.Setenv("FILESTASH_SFTP_USER", "ssh-user")
	recorder := tracetest.NewSpanRecorder()
	provider := sdk.NewTracerProvider(sdk.WithSpanProcessor(recorder))
	defer provider.Shutdown(t.Context())
	p := plugin{provider.Tracer("test")}
	gateway := p.start(tracer.TraceContext{}, "List", tracer.SpanOptions{
		Service: "gtw-sftp", Attributes: map[string]string{"sftp.session": "private:22:ssh-user"},
	})
	req := httptest.NewRequest("GET", "/api/files/ls", nil)
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	payload := fmt.Sprintf(`{"timestamp":%q,"filestash_auth":"sftp"}`, time.Now().Format(time.RFC3339))
	token, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, payload)
	if err != nil {
		t.Fatal(err)
	}
	req.RemoteAddr = "127.0.0.1:2222"
	req.Header.Set("Authorization", "Bearer "+token)
	tracer.Inject(gateway.TraceContext(), req)
	router := mux.NewRouter()
	router.HandleFunc("/api/files/ls", middleware.NewMiddlewareChain(func(app *core.App, w http.ResponseWriter, r *http.Request) {
		app.Authorization = token
		if _, err := session.FromRequest(r, app); err != nil {
			t.Fatal(err)
		}
		p.middleware(func(_ *core.App, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })(app, w, r)
	}, nil))
	router.ServeHTTP(httptest.NewRecorder(), req)
	gateway.Close()

	spans := recorder.Ended()
	if len(spans) != 2 || spans[0].SpanKind() != trace.SpanKindInternal || spans[1].Name() != "SFTP List" ||
		spans[0].Parent().SpanID() != spans[1].SpanContext().SpanID() {
		t.Fatal("SFTP request should be a child of the gateway operation")
	}
	attrs := attribute.NewSet(spans[1].Attributes()...)
	user, _ := attrs.Value("user.name")
	if user.AsString() != "ssh-user" || strings.Contains(fmt.Sprint(spans[1].Attributes()), "private") {
		t.Fatal("expected only the SSH account, without the session address")
	}
}
