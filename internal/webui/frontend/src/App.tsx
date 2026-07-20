import { useCallback, useEffect, useRef, useState } from 'react';
import { useWebSocket } from './useWebSocket';
import type {
  ChatMessage, Conversation, ImageSource, PersistedMessage,
  RequestPermissionRequest, AskUserQuestionRequest, SlashCommand,
  SessionUpdate, ToolCallState, InitializeResponse,
} from './types';
import { Update } from './types';
import {
  listConversations, newConversation, saveConversation,
  deleteConversation, snapshotMessages, titleFromPrompt,
} from './storage';
import { Sidebar } from './components/Sidebar';
import { Message } from './components/Message';
import { AssistantTurn } from './components/AssistantTurn';
import { Composer } from './components/Composer';
import { PermissionDialog, QuestionDialog } from './components/Dialogs';
import { useTheme } from './useTheme';

let msgCounter = 0;
function nextId(): string { return `m-${++msgCounter}-${Date.now().toString(36)}`; }

/** Coerce a server-provided raw value to a string.
 *  The backend sends rawInput/rawOutput as json.RawMessage, so the value can be
 *  a number, boolean, object, array, or null rather than a string. JSON-stringify
 *  non-string primitives/objects; preserve strings and empty/null as ''. */
function asString(v: unknown): string {
  if (v == null) return '';
  if (typeof v === 'string') return v;
  try { return JSON.stringify(v); } catch { return String(v); }
}

/** Rehydrate persisted messages into live ChatMessage[] (tools collapsed). */
function toChatMessages(pm: PersistedMessage[]): ChatMessage[] {
  return pm.map(m => ({
    id: m.id, role: m.role, content: m.content, timestamp: m.timestamp,
    toolCall: m.toolCall ? { ...m.toolCall, expanded: false } : undefined,
    images: m.images,
  }));
}

/** Build ContextMessage[] for session/load_context from persisted messages. */
function toContextMessages(pm: PersistedMessage[]): { role: 'user' | 'assistant' | 'tool'; content: string; toolName?: string; toolInput?: string; toolOutput?: string }[] {
  const out: { role: 'user' | 'assistant' | 'tool'; content: string; toolName?: string; toolInput?: string; toolOutput?: string }[] = [];
  for (const m of pm) {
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

/** Group consecutive assistant + tool messages into a single assistant turn.
 *  The backend splits an assistant reply into multiple assistant messages
 *  when tool calls interrupt streaming; at render time we re-join them so the
 *  tool cards appear inline within one coherent assistant bubble. */
function groupMessages(messages: ChatMessage[]): ChatMessage[][] {
  const groups: ChatMessage[][] = [];
  for (const msg of messages) {
    const current = groups[groups.length - 1];
    const currentFirst = current?.[0];
    const sameTurn = currentFirst &&
      ((currentFirst.role === 'assistant' || currentFirst.role === 'tool') &&
       (msg.role === 'assistant' || msg.role === 'tool'));
    if (sameTurn) {
      current!.push(msg);
    } else {
      groups.push([msg]);
    }
  }
  return groups;
}

export default function App() {
  const ws = useWebSocket();
  const { theme, toggle: toggleTheme } = useTheme();
  const [conversations, setConversations] = useState<Conversation[]>(() => listConversations());
  const [activeId, setActiveId] = useState<string | null>(() => conversations[0]?.id ?? null);
  const [messages, setMessages] = useState<ChatMessage[]>(() => {
    const first = conversations[0];
    return first ? toChatMessages(first.messages) : [];
  });
  const [input, setInput] = useState('');
  const [pending, setPending] = useState(false);
  const [pendingImages, setPendingImages] = useState<ImageSource[]>([]);
  const [commands, setCommands] = useState<SlashCommand[]>([]);
  const [agentName, setAgentName] = useState('Llamington');
  const [contextTokens, setContextTokens] = useState(0);
  const [maxTokens, setMaxTokens] = useState(0);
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
  const activeIdRef = useRef<string | null>(activeId);
  const messagesRef = useRef<ChatMessage[]>(messages);
  const streamingIdRef = useRef<string | null>(null);
  const loadedForSessionRef = useRef<string | null>(null);

  activeIdRef.current = activeId;
  messagesRef.current = messages;

  // Auto-scroll to bottom on new content.
  const scrollToBottom = useCallback(() => {
    const el = chatRef.current;
    if (!el) return;
    // Only auto-scroll if the user is already near the bottom.
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
    if (near) el.scrollTop = el.scrollHeight;
  }, []);
  useEffect(() => { scrollToBottom(); }, [messages, scrollToBottom]);

  // Persist active conversation whenever messages change.
  const persist = useCallback(() => {
    const id = activeIdRef.current;
    if (!id) return;
    setConversations(prev => {
      const conv = prev.find(c => c.id === id);
      if (!conv) return prev;
      const next = { ...conv, messages: snapshotMessages(messagesRef.current) };
      saveConversation(next);
      return prev.map(c => c.id === id ? next : c);
    });
  }, []);
  useEffect(() => { persist(); }, [messages, persist]);

  // ---- Session update handling (streaming, tools, etc.) ----
  const handleUpdate = useCallback((update: SessionUpdate & { __initialize__?: never }) => {
    // Synthetic initialize payload (from useWebSocket handshake).
    if ((update as { sessionUpdate: string }).sessionUpdate === '__initialize__') {
      const init = update.content as unknown as InitializeResponse;
      if (init?.agentCapabilities?.commands) setCommands(init.agentCapabilities.commands);
      if (init?.agentInfo?.name) setAgentName(init.agentInfo.name);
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
        // When a new tool call arrives, close the in-flight streaming assistant
        // message first. The backend only sends agent_message (the finalize
        // signal) once at the very end of the whole prompt, so without this the
        // model's text before AND after tool calls collapses into one assistant
        // bubble with every tool call dumped below it. Closing here breaks the
        // reply into sections separated by the tool calls, matching the TUI.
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

  // Register handlers for the component's lifetime. handleUpdate and
  // handleRequest are stable (useCallback with []), and onMessage/onRequest
  // return unsubscribers, so this runs once and cleans up on unmount.
  useEffect(() => {
    const offMsg = ws.onMessage(handleUpdate);
    const offReq = ws.onRequest(handleRequest);
    return () => { offMsg(); offReq(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // When a new session becomes ready, restore the active conversation's
  // context into the agent so history carries over a reconnect.
  useEffect(() => {
    if (!ws.sessionId) return;
    if (loadedForSessionRef.current === ws.sessionId) return;
    loadedForSessionRef.current = ws.sessionId;
    const conv = conversations.find(c => c.id === activeId);
    if (conv && conv.messages.length > 0) {
      ws.call('session/load_context', {
        sessionId: ws.sessionId,
        messages: toContextMessages(conv.messages),
      }).catch(() => { /* best effort */ });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ws.sessionId]);

  // ---- Conversation actions ----
  const selectConversation = useCallback((id: string) => {
    setActiveId(id);
    const conv = conversations.find(c => c.id === id);
    setMessages(conv ? toChatMessages(conv.messages) : []);
    streamingIdRef.current = null;
    // Reload context into the live session.
    if (ws.sessionId && conv && conv.messages.length > 0) {
      ws.call('session/load_context', {
        sessionId: ws.sessionId,
        messages: toContextMessages(conv.messages),
      }).catch(() => {});
    }
  }, [conversations, ws]);

  const startNewChat = useCallback(() => {
    const conv = newConversation();
    setConversations(listConversations());
    setActiveId(conv.id);
    setMessages([]);
    streamingIdRef.current = null;
  }, []);

  const removeConversation = useCallback((id: string) => {
    deleteConversation(id);
    const next = listConversations();
    setConversations(next);
    if (activeId === id) {
      const fallback = next[0] ?? null;
      setActiveId(fallback?.id ?? null);
      setMessages(fallback ? toChatMessages(fallback.messages) : []);
    }
  }, [activeId]);

  // ---- Send ----
  const sendPrompt = useCallback(async () => {
    const text = input.trim();
    if (!text || !ws.sessionId || pending) return;

    // Client-only slash commands (UI housekeeping).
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
      // Other slash commands (e.g. /model, /rag) are handled server-side:
      // fall through and send as a prompt.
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

    // Auto-title the conversation from the first user prompt.
    if (activeId) {
      setConversations(prev => {
        const conv = prev.find(c => c.id === activeId);
        if (!conv || conv.title !== 'New chat' || conv.messages.length > 0) return prev;
        const titled = { ...conv, title: titleFromPrompt(text) };
        saveConversation(titled);
        return prev.map(c => c.id === activeId ? titled : c);
      });
    }

    try {
      const resp = await ws.call('session/prompt', { sessionId: ws.sessionId, prompt: blocks });
      // Finalize any still-streaming message if the server didn't send agent_message.
      if (streamingIdRef.current) {
        const sid = streamingIdRef.current;
        streamingIdRef.current = null;
        setMessages(prev => prev.map(m => m.id === sid ? { ...m, streaming: false } : m));
      }
      if (resp.error) {
        setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error: ${resp.error!.message}`, timestamp: Date.now() }]);
      }
    } catch (err) {
      setMessages(prev => [...prev, { id: nextId(), role: 'system', content: `Error: ${String(err)}`, timestamp: Date.now() }]);
    } finally {
      setPending(false);
    }
  }, [input, ws, pending, commands, contextTokens, maxTokens, pendingImages, activeId]);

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

  const activeConv = conversations.find(c => c.id === activeId);

  return (
    <div className="app">
      <Sidebar
        conversations={conversations}
        activeId={activeId}
        connected={ws.connected}
        theme={theme}
        onToggleTheme={toggleTheme}
        onSelect={selectConversation}
        onNew={startNewChat}
        onDelete={removeConversation}
      />
      <main className="main">
        <header className="topbar">
          <div className="topbar-title">{activeConv?.title || 'Llamington'}</div>
          <div className="topbar-right">
            {contextTokens > 0 && <span className="ctx-pill" title="Context usage">{contextTokens} / {maxTokens} tok</span>}
          </div>
        </header>

        <div className="chat" ref={chatRef}>
          {messages.length === 0 && (
            <div className="empty-state">
              <div className="empty-logo">🍪</div>
              <h2>{agentName}</h2>
              <p>Type a message to start chatting with your AI agent.</p>
            </div>
          )}
          {groupMessages(messages).map(group => {
            const first = group[0];
            if (first.role === 'assistant') {
              return <AssistantTurn key={first.id} messages={group} onToggle={toggleTool} />;
            }
            return <Message key={first.id} msg={first} onToggle={toggleTool} />;
          })}
        </div>

        <Composer
          value={input}
          onChange={setInput}
          onSend={sendPrompt}
          disabled={pending || !ws.connected}
          pending={pending}
          pendingImages={pendingImages}
          onAttachImage={(img) => setPendingImages(prev => [...prev, img])}
          onClearImages={() => setPendingImages([])}
        />
      </main>

      {permissionDialog && (
        <PermissionDialog
          toolName={permissionDialog.toolName}
          rawInput={permissionDialog.rawInput}
          options={permissionDialog.options}
          onRespond={handlePermission}
        />
      )}
      {questionDialog && (
        <QuestionDialog questions={questionDialog.questions} onRespond={handleQuestionAnswer} />
      )}
    </div>
  );
}