// JSON-RPC 2.0 types for the WebSocket transport.
// Mirrors the Go jsonrpc package types.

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

// ACP types (mirrors internal/acp/types.go)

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
}

export interface ToolCallContent {
  type: 'content' | 'diff' | 'terminal';
  content?: ContentBlock;
}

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

export interface UserQuestion {
  question: string;
  header: string;
  multiSelect: boolean;
  options: UserQuestionOption[];
}

export interface UserQuestionOption {
  label: string;
  description: string;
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
}

export interface PermissionRuleInfo {
  kind: string;
  matchType: string;
  pattern?: string;
  allowed: boolean;
}

// Chat message types

export interface ChatMessage {
  id: string;
  role: 'user' | 'assistant' | 'system' | 'tool' | 'command';
  content: string;
  timestamp: number;
  toolCall?: ToolCallState;
}

export interface ToolCallState {
  id: string;
  title: string;
  kind: string;
  status: 'pending' | 'in_progress' | 'completed' | 'failed';
  rawInput: string;
  rawOutput: string;
  expanded: boolean;
}
