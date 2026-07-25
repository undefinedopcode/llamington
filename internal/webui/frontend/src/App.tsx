import { useCallback, useEffect, useRef, useState } from 'react';
import { useWebSocket } from './useWebSocket';
import type {
  ChatMessage, ImageSource, SessionSummary,
  RequestPermissionRequest, AskUserQuestionRequest, SlashCommand,
  SessionUpdate, ToolCallState, InitializeResponse, ContextMessage,
  PlanState,
} from './types';
import { Update } from './types';
import { Sidebar } from './components/Sidebar';
import { Message } from './components/Message';
import { Composer } from './components/Composer';
import { PermissionDialog, QuestionDialog } from './components/Dialogs';
import { PlanPanel } from './components/PlanPanel';
import { useTheme } from './useTheme';
import lamingtonLogo from './assets/lamington.svg';

let msgCounter = 0;
function nextId(): string { return `m-${++msgCounter}-${Date.now().toString(36)}`; }

// Starter prompts shown on the empty screen. Clicking one fills the composer
// (rather than sending) so it can be edited first. Phrased as things you'd
// actually ask a coding agent working in your repo.
const SUGGESTIONS = [
  'Explain what this project does and how it is structured',
  'Find and fix a bug in this codebase',
  'Summarize the changes in the last commit',
  'Write tests for a function I point you to',
];

/** Coerce a server-provided raw value to a string.
 *  The backend sends rawInput/rawOutput as json.RawMessage, so the value can be
 *  a number, boolean, object, array, or null rather than a string. JSON-stringify
 *  non-string primitives/objects; preserve strings and empty/null as ''. */
function asString(v: unknown): string {
  if (v == null) return '';
  if (typeof v === 'string') return v;
  try { return JSON.stringify(v); } catch { return String(v); }
}

/** localStorage cache for the currently-loaded session's rendered messages, so
 *  a page refresh shows the chat immediately before the server responds. The
 *  session *list* itself always comes from session/list (the transcript store). */
const CACHE_KEY = 'llamington.sessionCache.v1';
function loadCache(sessionId: string): ChatMessage[] {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (!raw) return [];
    const map = JSON.parse(raw) as Record<string, ChatMessage[]>;
    return map[sessionId] ?? [];
  } catch { return []; }
}
function saveCache(sessionId: string, msgs: ChatMessage[]): void {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    const map = raw ? (JSON.parse(raw) as Record<string, ChatMessage[]>) : {};
    map[sessionId] = msgs.filter(m => m.role !== 'command' && m.role !== 'system');
    localStorage.setItem(CACHE_KEY, JSON.stringify(map));
  } catch { /* quota / disabled — best effort */ }
}

/** Convert ContextMessages (from session/load) into renderable ChatMessages. */
function contextToChatMessages(msgs: ContextMessage[]): ChatMessage[] {
  const out: ChatMessage[] = [];
  for (const m of msgs) {
    if (m.role === 'user') {
      out.push({ id: nextId(), role: 'user', content: m.content, timestamp: Date.now() });
    } else if (m.role === 'assistant') {
      out.push({ id: nextId(), role: 'assistant', content: m.content, timestamp: Date.now() });
    } else if (m.role === 'tool') {
      out.push({
        id: nextId(), role: 'tool', content: '', timestamp: Date.now(),
        toolCall: {
          id: m.toolName ?? '',
          title: m.toolName ?? '',
          kind: '',
          status: 'completed',
          rawInput: m.toolInput ?? '',
          rawOutput: m.toolOutput ?? '',
          expanded: false,
        },
      });
    }
  }
  return out;
}

/** Build ContextMessage[] for session/load_context from rendered ChatMessages. */
function toContextMessages(msgs: ChatMessage[]): ContextMessage[] {
  const out: ContextMessage[] = [];
  for (const m of msgs) {
    if (m.role === 'user') out.push({ role: 'user', content: m.content });
    else if (m.role === 'assistant') out.push({ role: 'assistant', content: m.content });
    else if (m.role === 'tool' && m.toolCall) {
      out.push({
        role: 'tool',
        content: '',
        toolName: m.toolCall.title,
        toolInput: m.toolCall.rawInput,
        toolOutput: m.toolCall.rawOutput,
      });
    }
  }
  return out;
}

export default function App() {
  const ws = useWebSocket();
  const { theme, toggle: toggleTheme } = useTheme();
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [activeSessionId, setActiveSessionId] = useState<string | null>(null);
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [input, setInput] = useState('');
  const [pending, setPending] = useState(false);
  const [pendingImages, setPendingImages] = useState<ImageSource[]>([]);
  const [commands, setCommands] = useState<SlashCommand[]>([]);
  const [agentName, setAgentName] = useState('Llamington');
  const [model, setModel] = useState('');
  const [contextTokens, setContextTokens] = useState(0);
  const [maxTokens, setMaxTokens] = useState(0);
  const [plan, setPlan] = useState<PlanState | null>(null);
  const [planCollapsed, setPlanCollapsed] = useState(false);
  const [permissionDialog, setPermissionDialog] = useState<{
    id: number | string | null;
    toolName: string;
    rawInput?: string;
    options: { id: string; label: string; description?: string }[];
  } | null>(null);
  const [questionDialog, setQuestionDialog] = useState<{
    id: number | string | null;
    questions: AskUserQuestionRequest['questions'];
  } | null>(null);

  const chatRef = useRef<HTMLDivElement>(null);
  const activeIdRef = useRef<string | null>(activeSessionId);
  const messagesRef = useRef<ChatMessage[]>(messages);
  const streamingIdRef = useRef<string | null>(null);
  const loadedForSessionRef = useRef<string | null>(null);
  const loadingSessionRef = useRef<string | null>(null); // session/get in flight

  activeIdRef.current = activeSessionId;
  messagesRef.current = messages;

  // Auto-scroll to bottom on new content.
  const scrollToBottom = useCallback(() => {
    const el = chatRef.current;
    if (!el) return;
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
    if (near) el.scrollTop = el.scrollHeight;
  }, []);
  useEffect(() => { scrollToBottom(); }, [messages, scrollToBottom]);

  // Cache the active session's rendered messages so a refresh restores them.
  useEffect(() => {
    if (activeSessionId) saveCache(activeSessionId, messages);
  }, [messages, activeSessionId]);

  // Refresh the session list from the transcript store (the same source
  // /resume uses). Called on ready and after each prompt completes.
  const refreshSessions = useCallback(async () => {
    if (!ws.sessionId) return;
    const resp = await ws.call('session/list', { sessionId: ws.sessionId });
    if (resp.error) return;
    const list = (resp.result as { sessions?: SessionSummary[] }).sessions ?? [];
    setSessions(list);
  }, [ws]);

  // ---- Session update handling (streaming, tools, etc.) ----
  const handleUpdate = useCallback((update: SessionUpdate & { __initialize__?: never }) => {
    if ((update as { sessionUpdate: string }).sessionUpdate === '__initialize__') {
      const init = update.content as unknown as InitializeResponse;
      if (init?.agentCapabilities?.commands) setCommands(init.agentCapabilities.commands);
      if (init?.agentInfo?.name) setAgentName(init.agentInfo.name);
      if (init?.model) setModel(init.model);
      return;
    }

    switch (update.sessionUpdate) {
      case Update.AgentMessageChunk: {
        const text = (update.content as { type: string; text?: string } | undefined)?.text;
        if (!text) break;
        setMessages(prev => {
          let id = streamingIdRef.current;
          let next = prev;
          if (!id || !prev.find(m => m.id === id)) {
            id = nextId();
            streamingIdRef.current = id;
            next = [...prev, { id, role: 'assistant', content: '', timestamp: Date.now(), streaming: true }];
          }
          next = next.map(m => m.id === id ? { ...m, content: m.content + text } : m);
          return next;
        });
        break;
      }
      case Update.AgentMessage: {
        const id = streamingIdRef.current;
        streamingIdRef.current = null;
        if (id) {
          setMessages(prev => prev.map(m => m.id === id ? { ...m, streaming: false } : m));
        }
        break;
      }
      case Update.ToolCall:
      case Update.ToolCallUpdate: {
        const tc: ToolCallState = {
          id: update.toolCallId || '',
          title: update.title || '',
          kind: update.kind || '',
          status: (update.status as ToolCallState['status']) || 'pending',
          rawInput: asString(update.rawInput),
          rawOutput: asString(update.rawOutput),
          expanded: false,
        };
        const streamId = streamingIdRef.current;
        if (streamId) streamingIdRef.current = null;
        setMessages(prev => {
          const idx = prev.findIndex(m => m.toolCall?.id === tc.id);
          if (idx >= 0) {
            const m = prev[idx];
            return prev.map(x => x.id === m.id
              ? { ...x, toolCall: { ...(x.toolCall as ToolCallState), ...tc, rawOutput: tc.rawOutput || x.toolCall?.rawOutput || '', expanded: x.toolCall?.expanded ?? false } }
              : x);
          }
          let next = prev;
          if (streamId) next = next.map(m => m.id === streamId ? { ...m, streaming: false } : m);
          return [...next, { id: nextId(), role: 'tool', content: '', timestamp: Date.now(), toolCall: tc }];
        });
        break;
      }
      case Update.CommandOutput: {
        const text = (update.content as { text?: string })?.text;
        if (text) setMessages(prev => [...prev, { id: nextId(), role: 'command', content: text, timestamp: Date.now() }]);
        break;
      }
      case Update.ContextInfo: {
        if (update.estimatedTokens) setContextTokens(update.estimatedTokens);
        if (update.maxTokens) setMaxTokens(update.maxTokens);
        if (update.model) setModel(update.model);
        break;
      }
      case Update.PlanUpdate: {
        const pu = update.content as PlanState | undefined;
        if (pu && pu.title && pu.steps && pu.steps.length > 0) {
          setPlan(pu);
          // Auto-open the panel when a plan first appears.
          setPlanCollapsed(false);
        } else {
          setPlan(null);
        }
        break;
      }
    }
  }, []);

  const handleRequest = useCallback((method: string, params: unknown, id: number | string | null) => {
    if (method === 'session/request_permission') {
      const req = params as RequestPermissionRequest;
      setPermissionDialog({ id, toolName: req.toolCall.name, rawInput: req.toolCall.rawInput, options: req.options });
    } else if (method === 'session/ask_user_question') {
      const req = params as AskUserQuestionRequest;
      setQuestionDialog({ id, questions: req.questions });
    }
  }, []);

  useEffect(() => {
    const offMsg = ws.onMessage(handleUpdate);
    const offReq = ws.onRequest(handleRequest);
    return () => { offMsg(); offReq(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // On a fresh session (ready), load its cached messages if any, then refresh
  // the sidebar list. A reconnect creates a new server session, so we don't
  // auto-load a previous transcript here — the user picks one from the list.
  useEffect(() => {
    if (!ws.sessionId) return;
    if (loadedForSessionRef.current !== ws.sessionId) {
      loadedForSessionRef.current = ws.sessionId;
      setActiveSessionId(ws.sessionId);
      setMessages(loadCache(ws.sessionId));
    }
    refreshSessions();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ws.sessionId]);

  // ---- Session actions ----
  const selectSession = useCallback(async (id: string) => {
    if (loadingSessionRef.current === id) return;
    loadingSessionRef.current = id;
    setActiveSessionId(id);
    streamingIdRef.current = null;

    // Optimistically show cached messages while we fetch.
    setMessages(loadCache(id));

    try {
      const resp = await ws.call('session/load', { sessionId: id });
      if (resp.error) {
        setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error loading session: ${resp.error!.message}`, timestamp: Date.now() }]);
        return;
      }
      const ctx = (resp.result as { messages?: ContextMessage[] }).messages ?? [];
      const chat = contextToChatMessages(ctx);
      setMessages(chat);
      saveCache(id, chat);

      // Load the transcript into the live agent context, exactly like
      // selectConversation did before and like /resume does in the TUI.
      if (ws.sessionId && chat.length > 0) {
        ws.call('session/load_context', {
          sessionId: ws.sessionId,
          messages: toContextMessages(chat),
        }).catch(() => { /* best effort */ });
      }
    } catch (err) {
      setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error: ${String(err)}`, timestamp: Date.now() }]);
    } finally {
      loadingSessionRef.current = null;
    }
  }, [ws]);

  const startNewChat = useCallback(() => {
    // A "new chat" means: clear the rendered messages and restore an empty
    // context into the live agent. The server session stays the same (it's
    // the one the WebSocket is bound to); the next prompt starts a fresh
    // turn history on top of the (now empty) restored context.
    setActiveSessionId(ws.sessionId);
    setMessages([]);
    streamingIdRef.current = null;
    if (ws.sessionId) {
      ws.call('session/load_context', {
        sessionId: ws.sessionId,
        messages: [],
      }).catch(() => {});
      saveCache(ws.sessionId, []);
    }
  }, [ws]);

  // ---- Send ----
  const sendPrompt = useCallback(async () => {
    const text = input.trim();
    if (!text || !ws.sessionId || pending) return;

    if (text.startsWith('/')) {
      const [cmd] = text.split(/\s+/);
      if (cmd === '/help') {
        const help = commands.map(c => `/${c.name}${c.args ? ' ' + c.args : ''} — ${c.description || ''}`).join('\n');
        setMessages(prev => [...prev, { id: nextId(), role: 'command', content: `**Commands:**\n${help}`, timestamp: Date.now() }]);
        setInput('');
        return;
      }
      if (cmd === '/clear') {
        setMessages([]);
        streamingIdRef.current = null;
        setInput('');
        return;
      }
      if (cmd === '/context') {
        setMessages(prev => [...prev, { id: nextId(), role: 'command', content: `Context: ${contextTokens} / ${maxTokens} tokens`, timestamp: Date.now() }]);
        setInput('');
        return;
      }
    }

    const userMsg: ChatMessage = {
      id: nextId(), role: 'user', content: text, timestamp: Date.now(),
      images: pendingImages.length ? pendingImages : undefined,
    };
    setMessages(prev => [...prev, userMsg]);
    setInput('');
    setPending(true);

    const blocks: { type: string; text?: string; source?: ImageSource }[] = [{ type: 'text', text }];
    for (const img of pendingImages) blocks.push({ type: 'image', source: img });
    setPendingImages([]);

    try {
      const resp = await ws.call('session/prompt', { sessionId: ws.sessionId, prompt: blocks });
      if (streamingIdRef.current) {
        const sid = streamingIdRef.current;
        streamingIdRef.current = null;
        setMessages(prev => prev.map(m => m.id === sid ? { ...m, streaming: false } : m));
      }
      if (resp.error) {
        // The session/prompt RPC has a 2-minute client-side timeout, but the
        // model often keeps streaming past it via session/update notifications.
        // A 'timeout' here is not a real failure — the turn still completes
        // normally — so don't surface a confusing "Error: timeout" message.
        if (resp.error.message !== 'timeout') {
          setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error: ${resp.error!.message}`, timestamp: Date.now() }]);
        }
      }
    } catch (err) {
      setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error: ${String(err)}`, timestamp: Date.now() }]);
    } finally {
      setPending(false);
      // The transcript now has a new/updated entry — refresh the sidebar.
      refreshSessions();
    }
  }, [input, ws, pending, commands, contextTokens, maxTokens, pendingImages, refreshSessions]);

  // Interrupt the running turn. session/cancel is an ACP notification; the
  // agent stops the turn, session/prompt returns with stopReason "cancelled"
  // (not an error), and the finally-block in sendPrompt clears `pending`.
  const cancelPrompt = useCallback(() => {
    if (!ws.sessionId || !pending) return;
    ws.notify('session/cancel', { sessionId: ws.sessionId });
  }, [ws, pending]);

  const toggleTool = useCallback((msgId: string) => {
    setMessages(prev => prev.map(m =>
      m.id === msgId && m.toolCall
        ? { ...m, toolCall: { ...m.toolCall, expanded: !m.toolCall.expanded } }
        : m
    ));
  }, []);

  const handlePermission = useCallback((optionId: string) => {
    if (!permissionDialog) return;
    ws.sendResponse(permissionDialog.id, { outcome: { type: 'selected', optionId } });
    setPermissionDialog(null);
  }, [permissionDialog, ws]);

  const handleQuestionAnswer = useCallback((answers: Record<string, string>) => {
    if (!questionDialog) return;
    ws.sendResponse(questionDialog.id, { answers });
    setQuestionDialog(null);
  }, [questionDialog, ws]);

  const activeTitle = sessions.find(s => s.id === activeSessionId)?.preview
    || (activeSessionId === ws.sessionId ? 'New chat' : 'Llamington');

  return (
    <div className="app">
      <a className="skip-link" href="#chat-messages">Skip to chat</a>
      <Sidebar
        sessions={sessions}
        activeId={activeSessionId}
        connected={ws.connected}
        theme={theme}
        onToggleTheme={toggleTheme}
        onSelect={selectSession}
        onNew={startNewChat}
      />
      <main className="main">
        <header className="topbar">
          <div className="topbar-title">{activeTitle}</div>
          <div className="topbar-right">
            {model && <span className="model-pill" title="Active model">{model}</span>}
            {contextTokens > 0 && <span className="ctx-pill" title="Context usage">{contextTokens} / {maxTokens} tok</span>}
          </div>
        </header>

        <div className="chat" ref={chatRef} id="chat-messages" aria-live="polite" aria-label="Chat messages">
          {messages.length === 0 && (
            <div className="empty-state">
              <img className="empty-logo" src={lamingtonLogo} alt="" />
              <h2>{agentName}</h2>
              <p>Your local coding agent. Ask about the codebase, run commands, or edit files — it works right here in your project.</p>
              <div className="suggestions">
                {SUGGESTIONS.map(s => (
                  <button key={s} className="suggestion" onClick={() => setInput(s)}>{s}</button>
                ))}
              </div>
            </div>
          )}
          {messages.map((msg, i) => (
            <Message key={msg.id} msg={msg} prevRole={messages[i - 1]?.role} onToggle={toggleTool} />
          ))}
        </div>

        <Composer
          value={input}
          onChange={setInput}
          onSend={sendPrompt}
          onStop={cancelPrompt}
          disabled={pending || !ws.connected}
          pending={pending}
          commands={commands}
          pendingImages={pendingImages}
          onAttachImage={(img) => setPendingImages(prev => [...prev, img])}
          onClearImages={() => setPendingImages([])}
        />
      </main>

      {plan && (
        <PlanPanel
          plan={plan}
          collapsed={planCollapsed}
          onToggle={() => setPlanCollapsed(c => !c)}
        />
      )}

      {permissionDialog && (
        <PermissionDialog
          toolName={permissionDialog.toolName}
          rawInput={permissionDialog.rawInput}
          options={permissionDialog.options}
          onRespond={handlePermission}
          onCancel={() => {
            ws.sendResponse(permissionDialog.id, { outcome: { type: 'cancelled' } });
            setPermissionDialog(null);
          }}
        />
      )}
      {questionDialog && (
        <QuestionDialog
          questions={questionDialog.questions}
          onRespond={handleQuestionAnswer}
          onCancel={() => {
            ws.sendResponse(questionDialog.id, { answers: {} });
            setQuestionDialog(null);
          }}
        />
      )}
    </div>
  );
}