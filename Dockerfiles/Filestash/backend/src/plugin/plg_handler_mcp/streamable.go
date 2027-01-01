package plg_handler_mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"strings"

	virtualfs "github.com/mickael-kerjean/filestash/filestash-enterprise/plugins/plg_backend_virtualfs"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/impl"
	"github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/types"
	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type accessContextKey struct{}

// The server shares protocol definitions. Every request, including discovery
// and skill reads, must restore its own authenticated Filestash VFS.
func (s *Server) streamable() (core.HandlerFunc, error) {
	reader, err := newServer(false)
	if err != nil {
		return nil, err
	}
	writer, err := newServer(true)
	if err != nil {
		return nil, err
	}
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if r.Context().Value(accessContextKey{}).(*access).writable {
			return writer
		}
		return reader
	},
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 2 << 20})
	return func(_ *core.App, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		grant, err := s.open(r)
		if err != nil {
			s.unauthorized(w, r)
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accessContextKey{}, grant)))
	}, nil
}

func newServer(writable bool) (*mcp.Server, error) {
	caps := &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Resources: &mcp.ResourceCapabilities{}}
	caps.AddExtension(skills.ExtensionID, nil)
	instructions := "Use absolute virtual paths. Each call starts at /."
	if writable {
		instructions += " Read skill://publish-artifact/SKILL.md before publishing a private site."
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "Filestash", Version: env.APP_VERSION}, &mcp.ServerOptions{
		Capabilities: caps,
		Instructions: instructions,
	})
	if err := addSkills(server, writable); err != nil {
		return nil, err
	}
	// cd and pwd only make sense on the legacy, stateful SSE transport.
	for _, name := range []string{"ls", "cat"} {
		tool, err := impl.FindTool(name)
		if err != nil {
			return nil, err
		}
		mcp.AddTool(server, &mcp.Tool{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, any, error) {
			return invoke(ctx, tool, args, false)
		})
	}
	if writable {
		mcp.AddTool(server, &mcp.Tool{Name: "mkdir", Description: "Create one directory below an existing virtual folder."}, makeDirectory)
		mcp.AddTool(server, &mcp.Tool{Name: "save", Description: "Create a file. Set overwrite only to replace a file the user asked to update."}, saveFile)
	}
	return server, nil
}

type directoryInput struct {
	Path string `json:"path" jsonschema:"Absolute virtual directory path"`
}

type fileInput struct {
	Path      string `json:"path" jsonschema:"Absolute virtual file path"`
	Content   string `json:"content" jsonschema:"File contents as text or standard base64"`
	Base64    bool   `json:"base64,omitempty" jsonschema:"Decode binary content from base64"`
	Overwrite bool   `json:"overwrite,omitempty" jsonschema:"Allow replacing an existing file"`
}

func makeDirectory(ctx context.Context, _ *mcp.CallToolRequest, in directoryInput) (*mcp.CallToolResult, any, error) {
	return invoke(ctx, &types.Tool{Name: "mkdir", Run: impl.ToolFSMkdir}, map[string]any{"path": strings.TrimSuffix(in.Path, "/")}, false)
}

func saveFile(ctx context.Context, _ *mcp.CallToolRequest, in fileInput) (*mcp.CallToolResult, any, error) {
	if in.Base64 {
		data, err := base64.StdEncoding.Strict().DecodeString(in.Content)
		if err != nil {
			return nil, nil, errors.New("invalid base64 content")
		}
		in.Content = string(data)
	}
	if len(in.Content) > 1<<20 {
		return nil, nil, errors.New("file exceeds the 1 MiB MCP limit")
	}
	return invoke(ctx, &types.Tool{Name: "save", Run: impl.ToolFSSave}, map[string]any{"path": in.Path, "content": in.Content}, in.Overwrite)
}

func invoke(ctx context.Context, tool *types.Tool, args map[string]any, overwrite bool) (out *mcp.CallToolResult, structured any, err error) {
	// The SDK dispatches outside net/http's recovery boundary. Never log
	// provider panic values, which may contain user input or credentials.
	defer func() {
		if recover() != nil {
			utils.Log.Error("plg_handler_mcp::invoke tool=%s failed", tool.Name)
			out, err = nil, utils.ErrInternal
		}
	}()
	grant := ctx.Value(accessContextKey{}).(*access)
	app := *grant.app
	if tool.Name == "mkdir" || tool.Name == "save" {
		if !grant.writable {
			return nil, nil, utils.ErrPermissionDenied
		}
		filename, _ := args["path"].(string)
		if !path.IsAbs(filename) || filename == "/" || path.Clean(filename) != filename || strings.ContainsRune(filename, 0) {
			return nil, nil, errors.New("use an absolute path inside a virtual folder")
		}
		app.Context = virtualfs.WithWriteAccess(app.Context, overwrite)
	}
	if err := initBackend(&app); err != nil {
		return nil, nil, utils.ErrPermissionDenied
	}
	client := &types.UserSession{Backend: app.Backend, HomeDir: "/", CurrDir: "/"}
	result, err := runTool(&app, tool, map[string]any{"arguments": args}, client)
	if err != nil {
		if errors.Is(err, utils.ErrConflict) {
			return nil, nil, errors.New("file already exists or changed during the save")
		}
		// Storage errors can include physical paths and provider details.
		return nil, nil, errors.New("operation failed in the virtual filesystem")
	}
	out = &mcp.CallToolResult{IsError: result.IsError}
	if result.StructuredContent != nil {
		out.StructuredContent = result.StructuredContent
	}
	for _, item := range result.Content {
		out.Content = append(out.Content, &mcp.TextContent{Text: item.Text})
	}
	return out, nil, nil
}
