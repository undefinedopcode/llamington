package agent

import "context"

// subagentDepthKey carries the current nesting depth of subagent invocations.
// The top-level (parent) session runs at depth 0; each subagent tool call runs
// its child at depth+1. The bridge's createSubagentTool reads and increments
// this value to enforce MaxSubagentDepth.
type subagentDepthKey struct{}

// SubagentDepth returns the subagent nesting depth carried on ctx, or 0 when
// none is set (the top-level session). It is read-only; callers mutate depth
// by calling WithSubagentDepth to derive a new context for the child.
func SubagentDepth(ctx context.Context) int {
	if d, ok := ctx.Value(subagentDepthKey{}).(int); ok {
		return d
	}
	return 0
}

// WithSubagentDepth returns a context carrying the given subagent depth. The
// subagent tool uses this to stamp the child tool-call context with depth+1
// before invoking the child session, so a subagent spawned from within a
// subagent sees an incremented depth and can be capped.
func WithSubagentDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, subagentDepthKey{}, depth)
}