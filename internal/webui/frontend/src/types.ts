// JSON-RPC 2.0 + ACP types mirrored from internal/acp/types.go.

export interface JSONRPCRequest {
  jsonrpc: '2.0';
  id?: number | string;
  method: string;
  params?: unknown;
}

export interface JSONRPCResponse {
  jsonrpc: '2.0';
  id?: number | string | null;
  result?: unknown;
  error?: JSONRPCError;
}

export interface JSONRPCError {
  code: number;
  message: string;
  data?: unknown;
}

// ---- ACP content & tool call types ----

export interface ContentBlock {
  type: 'text' | 'image' | 'resource';
  text?: string;
  source?: ImageSource;
  resource?: ResourceData;
}

export interface ImageSource {
  type: string;
  media_type: string;
  data: string;
}

export interface ResourceData {
  uri: string;
  mimeType?: string;
  text?: string;
}

export interface ToolCallContent {
  type: 'content' | 'diff' | 'terminal';
  content?: ContentBlock;
}

export interface SessionUpdate {
  sessionUpdate: string;
  content?: ContentBlock | ToolCallContent[];
  toolCallId?: string;
  title?: string;
  kind?: string;
  status?: string;
  rawInput?: string;
  rawOutput?: string;
  estimatedTokens?: number;
  maxTokens?: number;
  model?: string;
}

// Update type constants (mirror acp.UpdateType*).
export const Update = {
  ToolCall: 'tool_call',
  ToolCallUpdate: 'tool_call_update',
  AgentMessage: 'agent_message',
  AgentMessageChunk: 'agent_message_chunk',
  CommandOutput: 'command_output',
  ContextInfo: 'context_info',
  PlanUpdate: 'plan_update',
} as const;

// ---- Plan (mirrors acp.PlanUpdate) ----

export type PlanStepStatus = 'pending' | 'in_progress' | 'completed' | 'skipped';

export interface PlanStep {
  id: string;
  title: string;
  description?: string;
  status: PlanStepStatus;
}

export interface PlanState {
  title: string;
  steps: PlanStep[];
}

// ---- Permission / question requests ----

export interface ToolCallInfo {
  toolCallId: string;
  name: string;
  title?: string;
  kind?: string;
  rawInput?: string;
}

export interface PermissionOption {
  id: string;
  label: string;
  description?: string;
}

export interface RequestPermissionRequest {
  sessionId: string;
  toolCall: ToolCallInfo;
  options: PermissionOption[];
}

export interface UserQuestionOption {
  label: string;
  description: string;
}

export interface UserQuestion {
  question: string;
  header: string;
  multiSelect: boolean;
  options: UserQuestionOption[];
}

export interface AskUserQuestionRequest {
  sessionId: string;
  questions: UserQuestion[];
}

export interface SlashCommand {
  name: string;
  description?: string;
  args?: string;
}

export interface InitializeResponse {
  protocolVersion: string;
  agentCapabilities?: {
    promptCapabilities?: { text?: boolean; image?: boolean; audio?: boolean };
    commands?: SlashCommand[];
  };
  agentInfo?: { name: string; version: string };
  authMethods: { id: string; description?: string }[];
  model?: string;
}

// ---- Chat model (frontend-only) ----

export type MessageRole = 'user' | 'assistant' | 'system' | 'tool' | 'command';

export type ToolStatus = 'pending' | 'in_progress' | 'completed' | 'failed';

export interface ToolCallState {
  id: string;
  title: string;
  kind: string;
  status: ToolStatus;
  rawInput: string;
  rawOutput: string;
  expanded: boolean;
}

export interface ChatMessage {
  id: string;
  role: MessageRole;
  content: string;
  timestamp: number;
  toolCall?: ToolCallState;
  /** images attached to a user message, for inline display */
  images?: ImageSource[];
  /** true while an assistant message is still being streamed */
  streaming?: boolean;
}

// What session/load_context expects, mirrored from acp.ContextMessage.
export interface ContextMessage {
  role: 'user' | 'assistant' | 'tool';
  content: string;
  toolName?: string;
  toolInput?: string;
  toolOutput?: string;
}

/** A resumable transcript session, from session/list. */
export interface SessionSummary {
  id: string;
  startTime: string; // ISO timestamp
  preview: string;
}

// ---- Artifacts (browser listing of the shared artifact store) ----

export type ArtifactScope = 'local' | 'global';

/** Metadata for a stored artifact, from artifact_list. */
export interface ArtifactInfo {
  uuid: string;
  title: string;
  tags?: string[];
  project?: string;
  scope: ArtifactScope;
  filePath?: string;
  createdAt: string; // ISO timestamp
  updatedAt: string; // ISO timestamp
}

/** artifact_list response: { artifacts: ArtifactInfo[] } */
export interface ArtifactListResult {
  artifacts: ArtifactInfo[];
}

/** artifact_read response: { html: string } */
export interface ArtifactReadResult {
  html: string;
}

// ---- Memory (mirror internal/memory.Entry) ----

export type MemoryKind = 'fact' | 'preference' | 'decision' | 'task' | 'episode';

export interface MemoryEntry {
  id: string;
  kind: MemoryKind;
  content: string;
  importance: number;
  createdAt: string;    // ISO timestamp
  lastAccessed: string; // ISO timestamp
  accessCount: number;
  origin: string;
  tags?: string[] | null;
}

/** memory_list response: { entries: MemoryEntry[] } */
export interface MemoryListResult {
  entries: MemoryEntry[];
}

// ---- Workflows (mirror internal/workflows engine types) ----

/** Lifecycle state of a workflow instance. */
export type WorkflowStatus = 'running' | 'succeeded' | 'failed' | 'cancelled' | 'paused';

/** One completed state visit in an instance's history. */
export interface WorkflowStepLog {
  state: string;
  started: string;   // ISO timestamp
  ended: string;     // ISO timestamp
  captured?: string; // context key written, if any
  nextState?: string;
  error?: string;
}

/** A single workflow instance snapshot (workflow_status response body). */
export interface WorkflowInstance {
  id: string;
  definition: string;
  status: WorkflowStatus;
  currentState: string;
  context: Record<string, unknown>;
  inputs: Record<string, unknown>;
  history: WorkflowStepLog[];
  createdAt: string; // ISO timestamp
  updatedAt: string; // ISO timestamp
  error?: string;
}

/** Listing view of a workflow instance (workflow_list entry). */
export interface WorkflowSummary {
  id: string;
  definition: string;
  status: WorkflowStatus;
  currentState: string;
  createdAt: string; // ISO timestamp
  updatedAt: string; // ISO timestamp
}

/** workflow_list response: { instances: WorkflowSummary[] } */
export interface WorkflowListResult {
  instances: WorkflowSummary[];
}

/** workflow_status response: { instance: WorkflowInstance } */
export interface WorkflowStatusResult {
  instance: WorkflowInstance;
}