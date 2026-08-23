// Codec for workflow restart directives carried inside a cron prompt.
//
// A workflow that reschedules itself (via its Reschedules rules) doesn't want
// the cron fire to arrive as a text prompt for a model to interpret — it wants
// a fresh run of the workflow to start directly, unattended. So the rescheduler
// stores the cron entry's Prompt as a machine-readable restart directive: a
// short JSON envelope prefixed by a magic marker. When the entry fires, the
// composition root's cron fire path recognises the magic marker and starts a
// new workflow instance instead of enqueuing a model prompt.
//
// The envelope must be indistinguishable from a normal prompt to anything that
// treats the whole string as text (it reads like a document), yet trivially
// recognisable to the cron fire path. The magic prefix is the marker; the JSON
// is the payload.
package workflows

import (
	"encoding/json"
	"fmt"
	"strings"
)

// restartDirectiveMagic is the line a restart-directive cron prompt begins
// with. It is designed to be safe to show as ordinary text if ever surfaced,
// while being an unambiguous signal to the cron fire path.
const restartDirectiveMagic = "WORKFLOW:RESTART:"

// RestartDirective is the payload of a cron entry whose fire should start a
// fresh workflow run rather than enqueue a text prompt. It carries everything
// the fire path needs to call Engine.Start.
type RestartDirective struct {
	// Definition is the workflow name to start.
	Definition string `json:"definition"`

	// Inputs overrides for the next run (resolved against definition defaults).
	Inputs map[string]any `json:"inputs,omitempty"`

	// CWD is the project working directory for child sessions.
	CWD string `json:"cwd,omitempty"`
}

// directiveEnvelope is the JSON structure written after the magic prefix.
type directiveEnvelope struct {
	Version int              `json:"version"`
	Restart RestartDirective `json:"restart"`
}

// EncodeRestartDirective renders a restart directive as a cron prompt string.
// A no-op-ish RestartDirective still encodes fine; the caller should supply a
// non-empty Definition.
func EncodeRestartDirective(d RestartDirective) (string, error) {
	if strings.TrimSpace(d.Definition) == "" {
		return "", fmt.Errorf("restart directive requires a workflow definition name")
	}
	data, err := json.Marshal(directiveEnvelope{Version: 1, Restart: d})
	if err != nil {
		return "", fmt.Errorf("encode restart directive: %w", err)
	}
	return restartDirectiveMagic + string(data), nil
}

// ParseRestartDirective reports whether the given cron prompt is a workflow
// restart directive, and returns the decoded directive when it is. Returns
// (nil, false) for any ordinary prompt.
func ParseRestartDirective(prompt string) (*RestartDirective, bool, error) {
	if !strings.HasPrefix(prompt, restartDirectiveMagic) {
		return nil, false, nil
	}
	body := strings.TrimPrefix(prompt, restartDirectiveMagic)
	var env directiveEnvelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		// Recognised as a directive but malformed — treat as an error so the
		// caller can log it rather than silently downgrade to a text prompt.
		return nil, false, fmt.Errorf("parse restart directive: %w", err)
	}
	return &env.Restart, true, nil
}
