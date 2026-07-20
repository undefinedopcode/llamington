// Package acp provides Agent Client Protocol types and constants.
package acp

// Agent-side methods (client calls these on the agent).
const (
	MethodInitialize         = "initialize"
	MethodAuthenticate       = "authenticate"
	MethodSessionNew         = "session/new"
	MethodSessionList        = "session/list"
	MethodSessionLoad        = "session/load"
	MethodSessionLoadContext = "session/load_context"
	MethodSessionPrompt      = "session/prompt"
	MethodSessionCancel      = "session/cancel" // notification
	MethodSessionSetMode     = "session/set_mode"
	MethodSessionGetPrompt   = "session/get_system_prompt"
	MethodSessionSetPrompt   = "session/set_system_prompt"

	MethodSessionListPermissions  = "session/list_permissions"
	MethodSessionClearPermissions = "session/clear_permissions"
)

// Client-side methods (agent calls these on the client).
const (
	MethodSessionUpdate            = "session/update" // notification
	MethodSessionRequestPermission = "session/request_permission"
	MethodFSReadTextFile           = "fs/read_text_file"
	MethodFSWriteTextFile          = "fs/write_text_file"
	MethodTerminalCreate           = "terminal/create"
	MethodTerminalOutput           = "terminal/output"
	MethodTerminalWaitForExit      = "terminal/wait_for_exit"
	MethodTerminalKill             = "terminal/kill"
	MethodTerminalRelease          = "terminal/release"
	MethodTaskStart                = "task/start"
	MethodTaskList                 = "task/list"
	MethodTaskStop                 = "task/stop"
	MethodTaskLogs                 = "task/logs"
	MethodTaskRead                 = "task/read"
	MethodTaskInput                = "task/input"
	MethodTaskRelease              = "task/release"
	MethodSessionAskUserQuestion   = "session/ask_user_question"
)
