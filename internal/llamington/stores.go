package llamington

import (
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
)

// Stores holds the shared subsystem handles the TUI itself reads from, as
// opposed to the ones only the agent's tools touch. They are grouped rather
// than passed individually because buildClient already returns five values
// besides the client, and each new browsable subsystem would otherwise widen
// that tuple again.
//
// Every field is nil when its subsystem is disabled, and may be nil in
// external mode (`-acp <path>`), where the ollama-acp subprocess owns the
// engine and everything hanging off it. Consumers must guard on nil and say
// so in the UI rather than assuming a store is present.
//
// Beware the typed-nil trap when populating these: assigning a nil
// *artifacts.Manager to the interface field yields a non-nil interface whose
// method calls panic. Always check the concrete pointer before assigning.
type Stores struct {
	// Workflows backs the /workflows view. Nil in external mode.
	Workflows bridge.WorkflowStore

	// Artifacts backs the /artifacts browser.
	Artifacts bridge.ArtifactStore

	// ArtifactsOwned reports whether the TUI constructed Artifacts for its
	// own use rather than sharing the engine's instance. It decides whether
	// the browser may re-Open the store to refresh: Manager.Open replaces the
	// in-memory index *without* holding the manager's mutex, so re-Opening an
	// instance the agent is also using races a concurrent artifact.create.
	//
	// A store the TUI owns has no other user in this process and so is safe
	// to re-Open; that is how the browser picks up artifacts created by the
	// subprocess in external mode. A shared store needs no refresh anyway —
	// the agent's own writes land in the index the browser lists from.
	ArtifactsOwned bool
}
