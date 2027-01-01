package plg_handler_mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v3"
)

// Only ship reviewed skills. User files on the mounts never become instructions.
//
//go:embed skills/*/SKILL.md
var skillFiles embed.FS

func addSkills(server *mcp.Server, writable bool) error {
	// New skills require an explicit grant before either catalog exposes them.
	names := []string{"browse-drive"}
	if writable {
		names = append(names, "publish-artifact")
	}
	var entries []*skills.Skill
	for _, name := range names {
		data, err := skillFiles.ReadFile("skills/" + name + "/SKILL.md")
		if err != nil {
			return err
		}
		// Frontmatter is the first YAML document. The SDK checks it against the manifest.
		var fields skills.Frontmatter
		if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&fields); err != nil {
			return err
		}
		uri := "skill://" + name + "/SKILL.md"
		entry := &skills.Skill{URI: uri, Frontmatter: fields, Resources: skills.StaticResources(&skills.Resource{
			URI: uri, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)), Size: int64(len(data)),
		})}
		if err := skills.VerifySkillMD(entry, data); err != nil {
			return err
		}
		const mime = "text/markdown"
		content := string(data)
		resource := &mcp.Resource{URI: uri, Name: fields.Name(), Description: fields.Description(), MIMEType: mime}
		server.AddResource(resource, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: content}}}, nil
		})
		entries = append(entries, entry)
	}
	return skills.Add(server, entries, &skills.ServerOptions{Limits: skills.BaselineLimits()})
}
