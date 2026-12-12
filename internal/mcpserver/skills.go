package mcpserver

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

const (
	skillsExtension = "io.modelcontextprotocol/skills"
	skillURI        = "skill://pi-panel/SKILL.md"
)

//go:embed skills/pi-panel/SKILL.md
var skillContent string

type skillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type skillEntry struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []skillResource `json:"resources"`
}

type listSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type getSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type listSkillsResult struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string       `json:"resultType"`
	Skills     []skillEntry `json:"skills"`
}

type getSkillResult struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string     `json:"resultType"`
	Skill      skillEntry `json:"skill"`
}

func registerSkill(server *mcp.Server) error {
	frontmatter, err := skillFrontmatter(skillContent)
	if err != nil {
		return fmt.Errorf("parse embedded skill: %w", err)
	}
	digest := sha256.Sum256([]byte(skillContent))
	entry := skillEntry{
		URI: skillURI, Frontmatter: frontmatter,
		Resources: []skillResource{{URI: skillURI, Digest: fmt.Sprintf("sha256:%x", digest), Size: len(skillContent)}},
	}
	cache := mcp.Cacheable{TTLMs: 300000, CacheScope: "public"}
	server.AddResource(&mcp.Resource{
		URI: skillURI, Name: "pi-panel", Description: frontmatter["description"].(string),
		MIMEType: "text/markdown", Size: int64(len(skillContent)),
	}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Cacheable: cache,
			Contents:  []*mcp.ResourceContents{{URI: skillURI, MIMEType: "text/markdown", Text: skillContent}},
		}, nil
	})
	if err := mcp.AddReceivingCustomMethod(server, "skills/list", func(_ context.Context, _ *mcp.ServerSession, params *listSkillsParams) (*listSkillsResult, error) {
		// 请求缺省 params 字段时 SDK 会传入 nil，必须兜底。
		if params == nil {
			params = &listSkillsParams{}
		}
		if params.Cursor != "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid cursor"}
		}
		return &listSkillsResult{Cacheable: cache, ResultType: "complete", Skills: []skillEntry{entry}}, nil
	}); err != nil {
		return fmt.Errorf("register skills/list: %w", err)
	}
	if err := mcp.AddReceivingCustomMethod(server, "skills/get", func(_ context.Context, _ *mcp.ServerSession, params *getSkillParams) (*getSkillResult, error) {
		if params == nil || params.URI != skillURI {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill URI"}
		}
		return &getSkillResult{Cacheable: cache, ResultType: "complete", Skill: entry}, nil
	}); err != nil {
		return fmt.Errorf("register skills/get: %w", err)
	}
	return nil
}

func skillFrontmatter(content string) (map[string]any, error) {
	content, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return nil, fmt.Errorf("missing frontmatter")
	}
	header, _, ok := strings.Cut(content, "\n---\n")
	if !ok {
		return nil, fmt.Errorf("missing frontmatter terminator")
	}
	var fields map[string]any
	if err := yaml.Unmarshal([]byte(header), &fields); err != nil {
		return nil, err
	}
	description, ok := fields["description"].(string)
	if fields["name"] != "pi-panel" || !ok || strings.TrimSpace(description) == "" {
		return nil, fmt.Errorf("invalid skill name or description")
	}
	return fields, nil
}
