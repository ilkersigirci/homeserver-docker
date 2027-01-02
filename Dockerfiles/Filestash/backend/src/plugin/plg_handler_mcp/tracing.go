package plg_handler_mcp

import (
	"errors"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/tracer"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/impl"
	"github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/types"
)

// Trace one registered tool invocation, never the SSE connection or raw arguments.
func runTool(app *core.App, tool *types.Tool, params map[string]any, client *types.UserSession) (*types.ToolResponse, error) {
	user := session.IdentityFromContext(app.Context).Username
	span := tracer.StartSpan(tracer.TraceContext{}, tool.Name, tracer.SpanOptions{
		Kind: tracer.KindServer, Service: "gtw-mcp",
		Attributes: map[string]string{"user.name": user, "filestash.backend": app.Session["type"]},
	})
	defer span.Close()
	app.Context = tracer.ContextWithTrace(app.Context, span.TraceContext())
	result, err := tool.Run(params, client)
	if err != nil {
		span.SetError(err)
		// Both transports expose tool errors. Keep provider paths and credentials private.
		switch {
		case errors.Is(err, utils.ErrConflict):
			err = errors.New("file already exists or changed during the save")
		case err != impl.ErrFileTooLarge && !utils.IsATranslatedError(err):
			err = utils.ErrFilesystemError
		}
	} else if result != nil && result.IsError {
		span.SetError(errors.New("MCP tool reported a failure"))
	}
	return result, err
}
