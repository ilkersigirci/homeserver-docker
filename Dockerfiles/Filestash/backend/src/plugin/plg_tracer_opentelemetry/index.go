// Package plg_tracer_opentelemetry bridges Filestash's native spans to OTLP/HTTP.
package plg_tracer_opentelemetry

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/tracer"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func init() {
	if strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true") ||
		(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") == "") {
		return
	}
	exporter, err := otlptracehttp.New(context.Background())
	if err != nil {
		log.Print("Filestash tracing disabled: cannot initialize OTLP exporter")
		return
	}
	// The SDK's bounded batch queue keeps network I/O off the request path.
	provider := sdk.NewTracerProvider(sdk.WithBatcher(exporter))
	p := plugin{provider.Tracer("filestash")}
	kernel.Hooks.Register.Tracer(p.start)
	kernel.Hooks.Register.Middleware(p.middleware)
	kernel.Hooks.Register.OnQuit(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	})
}

type plugin struct{ trace.Tracer }
type span struct{ trace.Span }

func (s span) Close() { s.End() }

func (s span) SetError(err error) {
	if err != nil {
		// Storage errors can contain filenames, URLs and credentials.
		s.SetStatus(codes.Error, "")
	}
}

func (s span) TraceContext() tracer.TraceContext {
	sc := s.SpanContext()
	if !sc.IsSampled() {
		return tracer.TraceContext{}
	}
	return tracer.TraceContext{TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String()}
}

func parentContext(ctx context.Context, parent tracer.TraceContext) context.Context {
	tid, err := trace.TraceIDFromHex(parent.TraceID)
	if err != nil {
		return ctx
	}
	sid, err := trace.SpanIDFromHex(parent.SpanID)
	if err != nil {
		return ctx
	}
	return trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled,
	}))
}

func (p plugin) start(parent tracer.TraceContext, name string, opts tracer.SpanOptions) tracer.ISpan {
	// Only these drivers supply fixed protocol operation names. Generic
	// transports include paths in names and sensitive metadata in attributes.
	ctx := parentContext(context.Background(), parent)
	kind := trace.SpanKindClient
	var source, user, backend string
	switch opts.Service {
	case "gtw-sftp":
		// Only file operations carry the gateway's authenticated session.
		// Never export its address or the name offered during authentication.
		account := os.Getenv("FILESTASH_SFTP_USER")
		if account != "" && strings.HasSuffix(opts.Attributes["sftp.session"], ":"+account) {
			user = account
		}
		name = "SFTP " + name
		kind, source = trace.SpanKindServer, "sftp"
	case "gtw-mcp":
		name = "MCP " + name
		kind, source = trace.SpanKindServer, "mcp"
		user, backend = opts.Attributes["user.name"], opts.Attributes["filestash.backend"]
	case "S3", "smb", "ftp", "sftp":
		if !trace.SpanContextFromContext(ctx).IsValid() {
			return tracer.Nop()
		}
		name = strings.ToUpper(opts.Service) + " " + name
	default:
		return tracer.Nop()
	}
	_, s := p.Start(ctx, name, trace.WithSpanKind(kind))
	if source != "" {
		operation(s, source, user, backend)
	}
	return span{s}
}

func operation(s trace.Span, source, user, backend string) {
	s.SetAttributes(attribute.String("filestash.source", source))
	if user != "" {
		s.SetAttributes(attribute.String("user.name", user))
	}
	if backend != "" {
		s.SetAttributes(attribute.String("filestash.backend", backend))
	}
}

func (p plugin) middleware(next core.HandlerFunc) core.HandlerFunc {
	return func(app *core.App, w http.ResponseWriter, r *http.Request) {
		// Route templates keep share IDs and other user input out of span names.
		route := mux.CurrentRoute(r)
		if route == nil {
			next(app, w, r)
			return
		}
		path, _ := route.GetPathTemplate()
		path = env.TrimBase(path)
		if r.Method == http.MethodOptions || path == "/api/files/watch" || !(strings.HasPrefix(path, "/api/files/") ||
			strings.HasPrefix(path, "/api/share") || strings.HasPrefix(path, "/api/session") ||
			strings.HasPrefix(path, "/api/metadata")) {
			next(app, w, r)
			return
		}
		ctx := propagation.TraceContext{}.Extract(app.Context, propagation.HeaderCarrier(r.Header))
		kind, source := trace.SpanKindServer, "web"
		if r.Header.Get("X-Forwarded-Proto") == "sftp" && r.Header.Get("X-Requested-With") == "SdkHttpRequest" {
			// The gateway already has a server span for this operation.
			kind, source = trace.SpanKindInternal, "sftp"
			ctx = parentContext(ctx, tracer.Extract(r))
		} else if app.Share.Id != "" {
			source = "share"
		}
		ctx, s := p.Start(ctx, r.Method+" "+path, trace.WithSpanKind(kind), trace.WithAttributes(
			attribute.String("http.request.method", r.Method), attribute.String("http.route", path),
		))
		defer s.End()
		var user string
		if source == "web" {
			user, _ = ctx.Value(session.OpenIDUsernameKey{}).(string)
		}
		operation(s, source, user, app.Session["type"])
		if id, err := trace.TraceIDFromHex(r.Header.Get("X-Request-Id")); err == nil {
			s.SetAttributes(attribute.String("filestash.request_id", id.String()))
		}
		app.Context = tracer.ContextWithTrace(ctx, span{s}.TraceContext())
		next(app, w, r.WithContext(app.Context))
		if res, ok := w.(interface{ Status() int }); ok {
			status := res.Status()
			if status == 0 {
				// Successful HEAD handlers can return without writing a response.
				status = http.StatusOK
			}
			s.SetAttributes(attribute.Int("http.response.status_code", status))
			if status >= 500 {
				s.SetStatus(codes.Error, "")
			}
		}
	}
}
