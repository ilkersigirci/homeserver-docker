package plg_handler_mcp

import (
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v3"
)

// Only ship reviewed skills. User files on the mounts never become instructions.
//
//go:embed skills/*/SKILL.md
var skillFiles embed.FS

func addSkills(server *mcp.Server, writable bool) error {
	dirs, err := skillFiles.ReadDir("skills")
	if err != nil {
		return err
	}
	var entries []*skills.Skill
	for _, dir := range dirs {
		if !writable && dir.Name() == "publish-artifact" {
			continue
		}
		data, err := skillFiles.ReadFile("skills/" + dir.Name() + "/SKILL.md")
		if err != nil {
			return err
		}
		content := string(data)
		header, _, _ := strings.Cut(strings.TrimPrefix(content, "---\n"), "\n---\n")
		var fields skills.Frontmatter
		if err := yaml.Unmarshal([]byte(header), &fields); err != nil {
			return err
		}
		uri := "skill://" + dir.Name() + "/SKILL.md"
		entry := &skills.Skill{URI: uri, Frontmatter: fields, Resources: skills.StaticResources(&skills.Resource{
			URI: uri, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)), Size: int64(len(data)),
		})}
		if err := skills.VerifySkillMD(entry, data); err != nil {
			return err
		}
		server.AddResource(&mcp.Resource{
			URI: uri, Name: fields.Name(), Description: fields.Description(), MIMEType: "text/markdown",
		}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: content}}}, nil
		})
		entries = append(entries, entry)
	}
	return skills.Add(server, entries, &skills.ServerOptions{Limits: skills.BaselineLimits()})
}
