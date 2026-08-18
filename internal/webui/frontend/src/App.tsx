import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useWebSocket } from './useWebSocket';
import type {
  ChatMessage, ImageSource, SessionSummary,
  RequestPermissionRequest, AskUserQuestionRequest, SlashCommand,
  ContextMessage, ArtifactInfo, ArtifactListResult,
  WorkflowSummary,
} from './types';
import { Update } from './types';
import { Sidebar } from './components/Sidebar';
import { Message } from './components/Message';
import { Composer } from './components/Composer';
import { PermissionDialog, QuestionDialog } from './components/Dialogs';
import { ConfirmDialog } from './components/ConfirmDialog';
import { ArtifactsBrowser } from './components/ArtifactsBrowser';
import { WorkflowsPanel } from './components/WorkflowsPanel';
import { SearchBar } from './components/SearchBar';
import { PlanPanel } from './components/PlanPanel';
import { useTheme } from './useTheme';
import { useToast } from './useToast';
import { useKeyboardShortcuts } from './useKeyboardShortcuts';
import { ToastContainer } from './components/ToastContainer';
import { useMessages, nextId } from './useMessages';
import { messagesToMarkdown } from './exportMarkdown';
import {
  loadCache, saveCache, contextToChatMessages, toContextMessages,
} from './sessionCache';
import lamingtonLogo from './assets/lamington.svg';

// Starter prompts shown on the empty screen.
const SUGGESTIONS = [
  'Explain what this project does and how it is structured',
  'Find and fix a bug in this codebase',
  'Summarize the changes in the last commit',
  'Write tests for a function I point you to',
];

export default function App() {
  const ws = useWebSocket();
  const { theme, toggle: toggleTheme } = useTheme();
  const { toasts, addToast, dismissToast } = useToast();
  const {
    messages, setMessages,
    commands, agentName, model,
    contextTokens, maxTokens,
    plan, planCollapsed, setPlanCollapsed,
    streamingIdRef,
    handleUpdate, toggleTool,
  } = useMessages();

  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [activeSessionId, setActiveSessionId] = useState<string | null>(null);
  const [input, setInput] = useState('');
  const [pending, setPending] = useState(false);
  const [pendingImages, setPendingImages] = useState<ImageSource[]>([]);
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
  const [showNewChatConfirm, setShowNewChatConfirm] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [searchVisible, setSearchVisible] = useState(false);
  const [searchActiveMatch, setSearchActiveMatch] = useState(0);
  // Mobile sidebar slide-in state. On narrow viewports (<720px) the sidebar is
  // off-canvas and only visible when sidebarOpen is true; a hamburger button in
  // the topbar toggles it. Auto-closed on session select / new chat so the list
  // doesn't stay pinned over the chat after a switch.
  const [sidebarOpen, setSidebarOpen] = useState(false);

  // Artifacts browser state.
  const [showArtifacts, setShowArtifacts] = useState(false);
  const [artifacts, setArtifacts] = useState<ArtifactInfo[]>([]);
  const [artifactsLoading, setArtifactsLoading] = useState(false);
  const [artifactsError, setArtifactsError] = useState<string | undefined>(undefined);
  // Mirror showArtifacts into a ref so the stable onMessage subscription can
  // read the latest value without resubscribing every render.
  const showArtifactsRef = useRef(false);
  useEffect(() => { showArtifactsRef.current = showArtifacts; }, [showArtifacts]);

  // Workflows panel state. The panel fetches from the shared workflow store via
  // the server-side intercept, independent of any active session. The running
  // count drives an unobtrusive chip in the topbar (mirrors the TUI's ⚙ wf chip).
  const [showWorkflows, setShowWorkflows] = useState(false);
  const [wfRunning, setWfRunning] = useState(0);

  const chatRef = useRef<HTMLDivElement>(null);
  const loadedForSessionRef = useRef<string | null>(null);
  const loadingSessionRef = useRef<string | null>(null);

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

  // Refresh the session list from the transcript store.
  const refreshSessions = useCallback(async () => {
    if (!ws.sessionId) return;
    const resp = await ws.call('session/list', { sessionId: ws.sessionId });
    if (resp.error) return;
    const list = (resp.result as { sessions?: SessionSummary[] }).sessions ?? [];
    setSessions(list);
  }, [ws]);

  // Fetch the artifact list from the shared store via the server-side intercept.
  // The store is process-wide, so this is independent of any active session.
  const refreshArtifacts = useCallback(async () => {
    setArtifactsLoading(true);
    setArtifactsError(undefined);
    const resp = await ws.call('artifact_list', {});
    setArtifactsLoading(false);
    if (resp.error) {
      setArtifactsError(resp.error.message);
      return;
    }
    const list = (resp.result as ArtifactListResult | null)?.artifacts ?? [];
    setArtifacts(list);
  }, [ws]);

  // Fetch the running-workflow count for the topbar chip from the shared store.
  // Polls every 10s so the chip appears/disappears as workflows start/finish,
  // without the user opening the panel. Best-effort: errors are silently
  // ignored (the store may be disabled in external mode).
  const refreshWfRunning = useCallback(async () => {
    const resp = await ws.call('workflow_list', {});
    if (resp.error) return;
    const list = (resp.result as { instances?: WorkflowSummary[] } | null)?.instances ?? [];
    setWfRunning(list.filter(s => s.status === 'running').length);
  }, [ws]);

  useEffect(() => {
    refreshWfRunning();
    const timer = setInterval(refreshWfRunning, 10000);
    return () => clearInterval(timer);
  }, [refreshWfRunning]);

  // Insert a markdown reference to an artifact into the composer. The link
  // points at the /artifact/<uuid> route the server serves; the link text is
  // the artifact title so the reference reads naturally in the prompt.
  const handleInsertArtifact = useCallback((uuid: string, title: string) => {
    setInput(prev => {
      const link = `[${title}](/artifact/${uuid})`;
      if (prev.trim() === '') return link;
      return `${prev}\n\n${link}`;
    });
    // Focus the composer textarea after inserting.
    requestAnimationFrame(() => {
      const ta = document.querySelector<HTMLTextAreaElement>('.composer-row textarea');
      ta?.focus();
    });
  }, []);

  // ---- Session update handling ----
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

  // Auto-refresh the artifacts browser when an artifact_* tool call completes
  // (create/update/delete), but only while the browser is open. Keeps the list
  // in sync without the user re-opening the modal.
  useEffect(() => {
    const offMsg = ws.onMessage((update) => {
      if (!showArtifactsRef.current) return;
      if (update.sessionUpdate !== Update.ToolCall && update.sessionUpdate !== Update.ToolCallUpdate) return;
      const title = update.title || '';
      if (!title.startsWith('artifact_')) return;
      if (update.status !== 'completed' && update.status !== 'failed') return;
      refreshArtifacts();
    });
    return () => { offMsg(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshArtifacts]);

  // On a fresh session (ready), load its cached messages if any.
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

  // ---- Keyboard shortcuts ----
  useKeyboardShortcuts([
    { key: 'n', ctrlOrCmd: true, handler: () => startNewChat() },
    {
      key: 'k', ctrlOrCmd: true,
      handler: () => {
        const ta = document.querySelector<HTMLTextAreaElement>('.composer-row textarea');
        ta?.focus();
      },
    },
    {
      key: 'f', ctrlOrCmd: true,
      handler: () => {
        setSearchVisible(true);
        setSearchQuery('');
        setSearchActiveMatch(0);
      },
    },
    {
      key: 'c', ctrlOrCmd: true, shift: true,
      handler: () => {
        const last = [...messages].reverse().find(m => m.role === 'assistant' && m.content);
        if (last) {
          navigator.clipboard.writeText(last.content).then(() => {
            addToast('Copied last response', 'success');
          });
        }
      },
    },
  ]);

  // ---- Search ----
  // searchableMessages is the subset we search over (user + assistant text).
  // searchMatchesByMsg maps each searchable message's index → the list of
  // match positions (char offsets into content) within that message. The flat
  // global match list is reconstructed only for the active-match pointer.
  const searchableMessages = messages.filter(m => m.role === 'user' || m.role === 'assistant');
  const searchMatchesByMsg = useMemo(() => {
    const byMsg: { msgIdx: number; positions: number[] }[] = [];
    if (!searchQuery) return byMsg;
    const q = searchQuery.toLowerCase();
    searchableMessages.forEach((m, i) => {
      const lower = m.content.toLowerCase();
      const positions: number[] = [];
      let idx = 0;
      while ((idx = lower.indexOf(q, idx)) !== -1) {
        positions.push(idx);
        idx++;
      }
      if (positions.length) byMsg.push({ msgIdx: i, positions });
    });
    return byMsg;
  }, [searchQuery, messages]);
  // Flat global match list, each entry tagged with its message index + char
  // position, so the active-match pointer can be mapped back to a message.
  const searchMatches = useMemo(() => {
    const flat: { msgIdx: number; pos: number }[] = [];
    for (const entry of searchMatchesByMsg) {
      for (const pos of entry.positions) flat.push({ msgIdx: entry.msgIdx, pos });
    }
    return flat;
  }, [searchMatchesByMsg]);
  const matchCount = searchMatches.length;
  const safeActive = matchCount > 0 ? searchActiveMatch % matchCount : 0;
  // The global active match, if any. Passed down so Message/Markdown can mark
  // the specific match that should be highlighted + scrolled into view.
  const activeGlobalMatch = matchCount > 0 ? searchMatches[safeActive] : null;
  // Precompute, for each messages-index, its index into searchableMessages
  // (user/assistant rows only). -1 means the row isn't searched. Used to map
  // the active match back to the message it lives in for highlight + scroll.
  const searchableIndexByMsgIndex = useMemo(() => {
    const map = new Array<number>(messages.length).fill(-1);
    let k = 0;
    for (let i = 0; i < messages.length; i++) {
      if (messages[i].role === 'user' || messages[i].role === 'assistant') {
        map[i] = k++;
      }
    }
    return map;
  }, [messages]);

  const searchNext = () => {
    if (matchCount === 0) return;
    setSearchActiveMatch(prev => (prev + 1) % matchCount);
  };
  const searchPrev = () => {
    if (matchCount === 0) return;
    setSearchActiveMatch(prev => (prev - 1 + matchCount) % matchCount);
  };

  // ---- Session actions ----
  const selectSession = useCallback(async (id: string) => {
    if (loadingSessionRef.current === id) return;
    loadingSessionRef.current = id;
    setActiveSessionId(id);
    streamingIdRef.current = null;
    setSidebarOpen(false);

    setMessages(loadCache(id));

    try {
      const resp = await ws.call('session/load', { sessionId: id });
      if (resp.error) {
        addToast(`Error loading session: ${resp.error!.message}`, 'error');
        return;
      }
      const ctx = (resp.result as { messages?: ContextMessage[] }).messages ?? [];
      const chat = contextToChatMessages(ctx);
      setMessages(chat);
      saveCache(id, chat);

      if (ws.sessionId && chat.length > 0) {
        ws.call('session/load_context', {
          sessionId: ws.sessionId,
          messages: toContextMessages(chat),
        }).catch(() => { /* best effort */ });
      }
    } catch (err) {
      addToast(`Error: ${String(err)}`, 'error');
    } finally {
      loadingSessionRef.current = null;
    }
  }, [ws, streamingIdRef, setMessages]);

  const doNewChat = useCallback(() => {
    setActiveSessionId(ws.sessionId);
    setMessages([]);
    streamingIdRef.current = null;
    setSidebarOpen(false);
    if (ws.sessionId) {
      ws.call('session/load_context', {
        sessionId: ws.sessionId,
        messages: [],
      }).catch(() => {});
      saveCache(ws.sessionId, []);
    }
  }, [ws, streamingIdRef, setMessages]);

  const startNewChat = useCallback(() => {
    // If there are messages, show a confirmation dialog first.
    if (messages.length > 0) {
      setShowNewChatConfirm(true);
      return;
    }
    doNewChat();
  }, [messages.length, doNewChat]);

  // Core send logic, extracted so both sendPrompt and handleRegenerate can use it.
  const doSend = useCallback(async (text: string, images: ImageSource[]) => {
    if (!ws.sessionId) return;

    const userMsg: ChatMessage = {
      id: nextId(), role: 'user', content: text, timestamp: Date.now(),
      images: images.length ? images : undefined,
    };
    setMessages(prev => [...prev, userMsg]);
    setPending(true);

    const blocks: { type: string; text?: string; source?: ImageSource }[] = [{ type: 'text', text }];
    for (const img of images) blocks.push({ type: 'image', source: img });

    try {
      const resp = await ws.call('session/prompt', { sessionId: ws.sessionId, prompt: blocks });
      if (streamingIdRef.current) {
        const sid = streamingIdRef.current;
        streamingIdRef.current = null;
        setMessages(prev => prev.map(m => m.id === sid ? { ...m, streaming: false } : m));
      }
      if (resp.error && resp.error.message !== 'timeout') {
        addToast(`Error: ${resp.error!.message}`, 'error');
      }
    } catch (err) {
      addToast(`Error: ${String(err)}`, 'error');
    } finally {
      setPending(false);
      refreshSessions();
    }
  }, [ws, streamingIdRef, setMessages, refreshSessions]);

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

    setInput('');
    setPendingImages([]);
    doSend(text, pendingImages);
  }, [input, ws, pending, commands, contextTokens, maxTokens, pendingImages, doSend, streamingIdRef, setMessages]);

  const cancelPrompt = useCallback(() => {
    if (!ws.sessionId || !pending) return;
    ws.notify('session/cancel', { sessionId: ws.sessionId });
  }, [ws, pending]);

  // Edit a user message: populate the composer with its content and remove
  // that message and everything after it (the conversation fork point).
  const handleEdit = useCallback((msgId: string, content: string) => {
    setMessages(prev => {
      const idx = prev.findIndex(m => m.id === msgId);
      if (idx < 0) return prev;
      return prev.slice(0, idx);
    });
    setInput(content);
    streamingIdRef.current = null;
  }, [setInput, streamingIdRef]);

  // Regenerate: find the user message preceding this assistant message and
  // resend it. Removes the assistant message and everything after it.
  const handleRegenerate = useCallback((msgId: string) => {
    setMessages(prev => {
      const idx = prev.findIndex(m => m.id === msgId);
      if (idx < 0) return prev;
      // Find the preceding user message.
      let userIdx = -1;
      for (let i = idx - 1; i >= 0; i--) {
        if (prev[i].role === 'user') { userIdx = i; break; }
      }
      if (userIdx < 0) return prev;
      const userMsg = prev[userIdx];
      const trimmed = prev.slice(0, idx);
      // Resend the user's original prompt.
      doSend(userMsg.content, userMsg.images ?? []);
      return trimmed;
    });
    streamingIdRef.current = null;
  }, [doSend, streamingIdRef]);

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
        open={sidebarOpen}
        onExport={() => {
          const md = messagesToMarkdown(messages, agentName);
          const blob = new Blob([md], { type: 'text/markdown' });
          const url = URL.createObjectURL(blob);
          const a = document.createElement('a');
          a.href = url;
          a.download = `llamington-${activeSessionId?.slice(0, 8) || 'chat'}-${new Date().toISOString().slice(0, 10)}.md`;
          a.click();
          URL.revokeObjectURL(url);
          addToast('Conversation exported', 'success');
        }}
        hasMessages={messages.length > 0}
        onDelete={(id) => {
          setSessions(prev => prev.filter(s => s.id !== id));
          // Clear the cache entry for this session.
          try {
            const raw = localStorage.getItem('llamington.sessionCache.v1');
            if (raw) {
              const map = JSON.parse(raw) as Record<string, unknown>;
              delete map[id];
              localStorage.setItem('llamington.sessionCache.v1', JSON.stringify(map));
            }
          } catch { /* best effort */ }
          // If the deleted session was active, switch to the current live session.
          if (activeSessionId === id) {
            setActiveSessionId(ws.sessionId);
            setMessages([]);
          }
        }}
      />
      {/* Mobile sidebar backdrop: a semi-opaque overlay that dims the chat and
          closes the sidebar when tapped. Only styled/visible below 720px when
          the sidebar is open (see .sidebar-backdrop in index.css). */}
      {sidebarOpen && <div className="sidebar-backdrop" onClick={() => setSidebarOpen(false)} />}
      <main className="main">
        <header className="topbar">
          <div className="topbar-title">
            {/* Mobile sidebar toggle. Only visible below 720px (see .hamburger
                in index.css). The sidebar is off-canvas on narrow viewports
                and unreachable without this button. */}
            <button
              className="hamburger"
              onClick={() => setSidebarOpen(o => !o)}
              aria-label="Toggle sidebar"
              aria-expanded={sidebarOpen}
              title="Toggle sidebar"
            >☰</button>
            <span className="topbar-title-text">{activeTitle}</span>
          </div>
          <div className="topbar-right">
            <button
              className="artifacts-btn"
              onClick={() => { setShowArtifacts(true); refreshArtifacts(); }}
              title="Browse artifacts"
              aria-label="Browse artifacts"
            >▦</button>
            <button
              className="workflows-btn"
              onClick={() => setShowWorkflows(true)}
              title="View workflows"
              aria-label="View workflows"
            >⚙</button>
            {wfRunning > 0 && (
              <span className="wf-chip" title={`${wfRunning} workflow(s) running`}>
                ⚙ {wfRunning}
              </span>
            )}
            {model && <span className="model-pill" title="Active model">{model}</span>}
            {contextTokens > 0 && maxTokens > 0 && (
              <span className="ctx-pill" title={`Context: ${contextTokens} / ${maxTokens} tokens`}>
                <span className="ctx-bar" style={{ width: `${Math.min(100, (contextTokens / maxTokens) * 100)}%` }} />
                <span className="ctx-label">{contextTokens}/{maxTokens}</span>
              </span>
            )}
          </div>
        </header>

        {searchVisible && (
          <SearchBar
            query={searchQuery}
            onChange={setSearchQuery}
            onClose={() => setSearchVisible(false)}
            matchCount={matchCount}
            activeMatch={safeActive}
            onNext={searchNext}
            onPrev={searchPrev}
          />
        )}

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
              <Message
                key={msg.id}
                msg={msg}
                prevRole={messages[i - 1]?.role}
                onToggle={toggleTool}
                onEdit={handleEdit}
                onRegenerate={handleRegenerate}
                searchQuery={searchVisible ? searchQuery : ''}
                searchActivePos={activeGlobalMatch && activeGlobalMatch.msgIdx === searchableIndexByMsgIndex[i] ? activeGlobalMatch.pos : -1}
                searchMatchPositions={searchVisible && searchableIndexByMsgIndex[i] >= 0
                  ? searchMatchesByMsg.find(e => e.msgIdx === searchableIndexByMsgIndex[i])?.positions ?? []
                  : []}
              />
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
          history={messages.filter(m => m.role === 'user').map(m => m.content)}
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
            // Send an explicit cancel rather than empty answers. The bridge maps
            // result.Cancelled -> "User cancelled the question." (and treats an
            // empty-answers response as success-with-nothing). Sending cancelled
            // matches the TUI's wire format and stops the model from reading a
            // misclick-cancel as "the user answered with nothing".
            ws.sendResponse(questionDialog.id, { cancelled: true });
            setQuestionDialog(null);
          }}
        />
      )}
      {showNewChatConfirm && (
        <ConfirmDialog
          title="Start new chat?"
          message="This will clear the current conversation. You can still find it in the sidebar."
          confirmLabel="New chat"
          cancelLabel="Cancel"
          onConfirm={() => { setShowNewChatConfirm(false); doNewChat(); }}
          onCancel={() => setShowNewChatConfirm(false)}
        />
      )}
      {showArtifacts && (
        <ArtifactsBrowser
          artifacts={artifacts}
          loading={artifactsLoading}
          error={artifactsError}
          onClose={() => setShowArtifacts(false)}
          onInsert={handleInsertArtifact}
        />
      )}
      {showWorkflows && (
        <WorkflowsPanel
          wsCall={ws.call}
          onClose={() => setShowWorkflows(false)}
        />
      )}
      <ToastContainer toasts={toasts} onDismiss={dismissToast} />
    </div>
  );
}
