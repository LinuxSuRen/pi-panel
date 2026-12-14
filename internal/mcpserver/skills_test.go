package mcpserver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSkillProtocol(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			server, err := New(Config{Store: st, GPIO: gpio.NewMock()})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			ct, stp := mcp.NewInMemoryTransports()
			ss, err := server.MCP().Connect(ctx, stp, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			client := mcp.NewClient(&mcp.Implementation{Name: "skills-test", Version: "1"}, nil)
			if err := mcp.AddSendingCustomMethod[*listSkillsParams, *listSkillsResult](client, "skills/list"); err != nil {
				t.Fatal(err)
			}
			if err := mcp.AddSendingCustomMethod[*getSkillParams, *getSkillResult](client, "skills/get"); err != nil {
				t.Fatal(err)
			}
			cs, err := client.Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()

			if version == "2026-07-28" {
				discovery, err := cs.Discover(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				if discovery.Capabilities.Resources == nil || discovery.Capabilities.Tools == nil ||
					discovery.Capabilities.Logging == nil || discovery.Capabilities.Extensions[skillsExtension] == nil {
					t.Fatalf("missing skills/resources capabilities: %+v", discovery.Capabilities)
				}
			}
			list, err := mcp.CallCustomMethod[*listSkillsParams, *listSkillsResult](ctx, cs, "skills/list", &listSkillsParams{})
			if err != nil {
				t.Fatal(err)
			}
			if list.ResultType != "complete" || list.TTLMs <= 0 || list.CacheScope != "public" || len(list.Skills) != 1 {
				t.Fatalf("invalid skills/list result: %+v", list)
			}
			entry := list.Skills[0]
			get, err := mcp.CallCustomMethod[*getSkillParams, *getSkillResult](ctx, cs, "skills/get", &getSkillParams{URI: entry.URI})
			if err != nil || get.ResultType != "complete" || get.TTLMs <= 0 || get.CacheScope != "public" || !reflect.DeepEqual(get.Skill, entry) {
				t.Fatalf("skills/get = %+v, %v", get, err)
			}
			content, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: entry.URI})
			if err != nil || len(content.Contents) != 1 {
				t.Fatalf("resources/read = %+v, %v", content, err)
			}
			text := content.Contents[0].Text
			digest := sha256.Sum256([]byte(text))
			if entry.URI != skillURI || len(entry.Resources) != 1 ||
				entry.Resources[0].URI != entry.URI || entry.Resources[0].Size != len(text) ||
				entry.Resources[0].Digest != fmt.Sprintf("sha256:%x", digest) {
				t.Fatalf("manifest does not match resource: %+v", entry)
			}
			frontmatter, err := skillFrontmatter(text)
			if err != nil || !reflect.DeepEqual(frontmatter, entry.Frontmatter) {
				t.Fatalf("frontmatter mismatch: %+v, %v", frontmatter, err)
			}
			if content.Contents[0].MIMEType != "text/markdown" {
				t.Fatalf("unexpected MIME type %q", content.Contents[0].MIMEType)
			}
			resources, err := cs.ListResources(ctx, nil)
			if err != nil || len(resources.Resources) != 1 || resources.Resources[0].URI != entry.URI {
				t.Fatalf("resources/list = %+v, %v", resources, err)
			}
			_, err = mcp.CallCustomMethod[*getSkillParams, *getSkillResult](ctx, cs, "skills/get", &getSkillParams{URI: "skill://unknown/SKILL.md"})
			assertInvalidParams(t, err)
			_, err = mcp.CallCustomMethod[*listSkillsParams, *listSkillsResult](ctx, cs, "skills/list", &listSkillsParams{Cursor: "invalid"})
			assertInvalidParams(t, err)
			_, err = cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://unknown/SKILL.md"})
			assertInvalidParams(t, err)
		})
	}
}

func assertInvalidParams(t *testing.T, err error) {
	t.Helper()
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("error = %v, want invalid params", err)
	}
}

// TestSkillDocumentsSwitchIdentifierFields 防止 Skill 再次漏掉 GPIO alias 字段，
// 导致模型在 switches[] 里找不存在的 name 字段而误报设备不存在。
func TestSkillDocumentsSwitchIdentifierFields(t *testing.T) {
	for _, want := range []string{
		"**Always call `list_switches` first**",
		"never guess",
		"`switches[]` (GPIO): identified by `alias`",
		"**no `name` field**",
		"`bluetooth_switches[]`: identified by `id`",
		"`xiaomi_switches[]`: identified by `id`",
		"A GPIO switch is found only through its `alias`",
		"with the GPIO `alias` as the `name` value",
	} {
		if !strings.Contains(skillContent, want) {
			t.Errorf("SKILL.md missing switch identifier guidance %q", want)
		}
	}

	// frontmatter 的 description 是模型决定是否加载 Skill 的唯一入口，
	// 必须明确“先 list_switches、按字段解析标识”，否则开关任务不会触发加载。
	frontmatter, err := skillFrontmatter(skillContent)
	if err != nil {
		t.Fatal(err)
	}
	description, _ := frontmatter["description"].(string)
	for _, want := range []string{"list_switches first", "alias", "never guess"} {
		if !strings.Contains(description, want) {
			t.Errorf("skill description missing %q: %q", want, description)
		}
	}
}

func TestSkillFrontmatterRejectsInvalid(t *testing.T) {
	for _, content := range []string{
		"", "---\nname: pi-panel\n", "---\nname: other\ndescription: test\n---\n",
		"---\nname: pi-panel\ndescription: ''\n---\n", "---\nname: [\n---\n",
	} {
		if _, err := skillFrontmatter(content); err == nil {
			t.Errorf("accepted invalid frontmatter %q", content)
		}
	}
}
