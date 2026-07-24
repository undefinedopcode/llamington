// Package bridge — artifact tool builders.
//
// These build the five built-in artifact.* tools that publish and manage
// self-contained HTML documents via an injected ArtifactStore (a shared
// *artifacts.Manager). The tools are registered in SetupSession after the
// memory tools when a store is present and enabled.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
)

// createArtifactCreateTool builds the artifact.create tool. The projectDir
// (session CWD) is stamped onto created artifacts so list can filter by it.
func (b *Bridge) createArtifactCreateTool(store ArtifactStore, projectDir string) agent.Tool {
	return agent.Tool{
		Name:        artifacts.ToolCreate,
		Description: artifacts.ToolDescriptions[artifacts.ToolCreate],
		Parameters:  json.RawMessage(artifacts.SchemaCreate),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			title, _ := args["title"].(string)
			if strings.TrimSpace(title) == "" {
				return "Error: title is required", nil
			}
			htmlBody, _ := args["html"].(string)
			if strings.TrimSpace(htmlBody) == "" {
				return "Error: html is required", nil
			}
			style, _ := args["style"].(string)
			if style == "" {
				style = "default"
			}
			tags := stringSliceField(args, "tags")

			a, err := store.Create(ctx, artifacts.CreateArgs{
				Title:   title,
				HTML:    htmlBody,
				Tags:    tags,
				Style:   style,
				Project: projectDir,
			})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Created artifact %q (uuid=%s).\nURL: /artifact/%s\nFile: %s",
				a.Title, a.UUID, a.UUID, a.FilePath), nil
		},
	}
}

// createArtifactReadTool builds the artifact.read tool.
func (b *Bridge) createArtifactReadTool(store ArtifactStore) agent.Tool {
	return agent.Tool{
		Name:        artifacts.ToolRead,
		Description: artifacts.ToolDescriptions[artifacts.ToolRead],
		Parameters:  json.RawMessage(artifacts.SchemaRead),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			uuid, _ := args["uuid"].(string)
			if strings.TrimSpace(uuid) == "" {
				return "Error: uuid is required", nil
			}
			content, err := store.Read(ctx, uuid)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return content, nil
		},
	}
}

// createArtifactListTool builds the artifact.list tool.
func (b *Bridge) createArtifactListTool(store ArtifactStore) agent.Tool {
	return agent.Tool{
		Name:        artifacts.ToolList,
		Description: artifacts.ToolDescriptions[artifacts.ToolList],
		Parameters:  json.RawMessage(artifacts.SchemaList),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			tag, _ := args["tag"].(string)
			project, _ := args["project"].(string)
			arts, err := store.List(ctx, artifacts.ListArgs{Tag: tag, Project: project})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			if len(arts) == 0 {
				return "No artifacts found.", nil
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("%d artifact(s):\n\n", len(arts)))
			for _, a := range arts {
				tags := strings.Join(a.Tags, ", ")
				sb.WriteString(fmt.Sprintf("- %s  uuid=%s  title=%q  tags=[%s]  scope=%s  created=%s\n",
					a.UUID, a.UUID, a.Title, tags, a.Scope, a.CreatedAt.Format("2006-01-02 15:04:05")))
			}
			return sb.String(), nil
		},
	}
}

// createArtifactUpdateTool builds the artifact.update tool.
func (b *Bridge) createArtifactUpdateTool(store ArtifactStore) agent.Tool {
	return agent.Tool{
		Name:        artifacts.ToolUpdate,
		Description: artifacts.ToolDescriptions[artifacts.ToolUpdate],
		Parameters:  json.RawMessage(artifacts.SchemaUpdate),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			uuid, _ := args["uuid"].(string)
			if strings.TrimSpace(uuid) == "" {
				return "Error: uuid is required", nil
			}
			var upd artifacts.UpdateArgs
			upd.UUID = uuid
			if v, ok := args["html"].(string); ok && strings.TrimSpace(v) != "" {
				upd.HTML = &v
			}
			if v, ok := args["title"].(string); ok && strings.TrimSpace(v) != "" {
				upd.Title = &v
			}
			if _, ok := args["tags"]; ok {
				upd.Tags = stringSliceField(args, "tags")
			}
			a, err := store.Update(ctx, upd)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Updated artifact %q (uuid=%s). URL: /artifact/%s", a.Title, a.UUID, a.UUID), nil
		},
	}
}

// createArtifactDeleteTool builds the artifact.delete tool.
func (b *Bridge) createArtifactDeleteTool(store ArtifactStore) agent.Tool {
	return agent.Tool{
		Name:        artifacts.ToolDelete,
		Description: artifacts.ToolDescriptions[artifacts.ToolDelete],
		Parameters:  json.RawMessage(artifacts.SchemaDelete),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			uuid, _ := args["uuid"].(string)
			if strings.TrimSpace(uuid) == "" {
				return "Error: uuid is required", nil
			}
			if err := store.Delete(ctx, uuid); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Deleted artifact %s.", uuid), nil
		},
	}
}

// Compile-time check that *artifacts.Manager satisfies ArtifactStore.
var _ ArtifactStore = (*artifacts.Manager)(nil)

// Compile-time check that *artifacts.Manager satisfies ArtifactStore.
var _ ArtifactStore = (*artifacts.Manager)(nil)
