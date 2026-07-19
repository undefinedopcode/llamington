import { useEffect, useRef, useState, useCallback } from 'react';
import { useWebSocket } from './useWebSocket';
import type {
  ChatMessage, ToolCallState, SessionUpdate, ToolCallContent,
  RequestPermissionRequest, AskUserQuestionRequest, PermissionOption,
  UserQuestion, SlashCommand, ImageSource,
} from './types';

let msgCounter = 0;
function nextId(): string { return `msg-${++msgCounter}-${Date.now()}`; }

export default function App() {
  const ws = useWebSocket();
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [input, setInput] = useState('');
  const [pending, setPending] = useState(false);
  const pendingRef = useRef(false); // guard against double-sends before re-render
  const [streaming, setStreaming] = useState('');
  const [commands, setCommands] = useState<SlashCommand[]>([]);
  const [modelName, setModelName] = useState('');
  const [contextTokens, setContextTokens] = useState(0);
  const [maxTokens, setMaxTokens] = useState(0);
  const [pendingImages, setPendingImages] = useState<ImageSource[]>([]);
  const [permissionDialog, setPermissionDialog] = useState<{
    id: number | string | null;
    toolCall: RequestPermissionRequest['toolCall'];
    options: PermissionOption[];
  } | null>(null);
  const [questionDialog, setQuestionDialog] = useState<{
    id: number | string | null;
    questions: UserQuestion[];
  } | null>(null);
  const chatRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const streamRef = useRef('');

  // Auto-scroll
  useEffect(() => {
    if (chatRef.current) {
      chatRef.current.scrollTop = chatRef.current.scrollHeight;
    }
  }, [messages, streaming]);

  // Handle session updates from the server
  const handleUpdate = useCallback((update: SessionUpdate) => {
    switch (update.sessionUpdate) {
      case 'agent_message_chunk': {
        const content = update.content as { type: string; text?: string } | undefined;
        if (content?.type === 'text' && content.text) {
          streamRef.current += content.text;
          setStreaming(streamRef.current);
        }
        break;
      }
      case 'agent_message': {
        if (streamRef.current) {
          setMessages(prev => [...prev, {
            id: nextId(),
            role: 'assistant',
            content: streamRef.current,
            timestamp: Date.now(),
          }]);
          streamRef.current = '';
          setStreaming('');
        }
        break;
      }
      case 'tool_call_update':
      case 'tool_call': {
        const tc: ToolCallState = {
          id: update.toolCallId || '',
          title: update.title || '',
          kind: update.kind || '',
          status: (update.status as ToolCallState['status']) || 'pending',
          rawInput: update.rawInput || '',
          rawOutput: update.rawOutput || '',
          expanded: false,
        };

        setMessages(prev => {
          const existing = prev.find(m => m.toolCall?.id === tc.id);
          if (existing) {
            return prev.map(m =>
              m.toolCall?.id === tc.id
                ? { ...m, toolCall: { ...m.toolCall, ...tc, rawOutput: tc.rawOutput || m.toolCall.rawOutput } }
                : m
            );
          }
          return [...prev, {
            id: nextId(),
            role: 'tool',
            content: '',
            timestamp: Date.now(),
            toolCall: tc,
          }];
        });
        break;
      }
      case 'context_info': {
        if (update.estimatedTokens) setContextTokens(update.estimatedTokens);
        if (update.maxTokens) setMaxTokens(update.maxTokens);
        break;
      }
      case 'command_output': {
        const text = (update.content as { type: string; text?: string })?.text;
        if (text) {
          setMessages(prev => [...prev, {
            id: nextId(),
            role: 'system',
            content: text,
            timestamp: Date.now(),
          }]);
        }
        break;
      }
    }
  }, []);

  // Handle server requests (permissions, questions)
  const handleRequest = useCallback((method: string, params: unknown, id: number | string | null) => {
    switch (method) {
      case 'session/request_permission': {
        const req = params as RequestPermissionRequest;
        setPermissionDialog({ id, toolCall: req.toolCall, options: req.options });
        break;
      }
      case 'session/ask_user_question': {
        const req = params as AskUserQuestionRequest;
        setQuestionDialog({ id, questions: req.questions });
        break;
      }
    }
  }, []);

  // Register handlers
  useEffect(() => {
    ws.onMessage(handleUpdate);
    ws.onRequest(handleRequest);
  }, [ws, handleUpdate, handleRequest]);

  // Connect on mount
  useEffect(() => {
    ws.connect();
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  // Handle image upload
  const handleImageUpload = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;

    const reader = new FileReader();
    reader.onload = () => {
      const dataUrl = reader.result as string;
      // data:image/png;base64,xxxxx
      const match = dataUrl.match(/^data:(image\/\w+);base64,(.+)$/);
      if (match) {
        setPendingImages(prev => [...prev, {
          type: 'base64',
          media_type: match[1],
          data: match[2],
        }]);
        setMessages(prev => [...prev, {
          id: nextId(),
          role: 'command',
          content: `Image queued: ${formatSize(file.size)} ${match[1]}`,
          timestamp: Date.now(),
        }]);
      }
    };
    reader.readAsDataURL(file);
    // Reset so the same file can be re-selected
    if (fileRef.current) fileRef.current.value = '';
  }, []);

  // Send prompt
  const sendPrompt = useCallback(async () => {
    const text = input.trim();
    if (!text || !ws.sessionId || pendingRef.current) return;

    setInput('');
    pendingRef.current = true;
    setPending(true);

    // Handle client-side slash commands
    if (text.startsWith('/')) {
      const parts = text.split(/\s+/);
      const cmd = parts[0];

      if (cmd === '/help') {
        const helpText = commands.map(c =>
          `  /${c.name}${c.args ? ' ' + c.args : ''}  - ${c.description || ''}`
        ).join('\n');
        setMessages(prev => [...prev, {
          id: nextId(), role: 'command',
          content: 'Available commands:\n' + helpText + '\n  /image  - Queue an image for the next prompt\n  /image clear  - Clear queued images',
          timestamp: Date.now(),
        }]);
        pendingRef.current = false;
        setPending(false);
        return;
      }

      if (cmd === '/clear') {
        setMessages([]);
        pendingRef.current = false;
        setPending(false);
        return;
      }

      if (cmd === '/context') {
        setMessages(prev => [...prev, {
          id: nextId(), role: 'command',
          content: `Context: ${contextTokens} / ${maxTokens} tokens`,
          timestamp: Date.now(),
        }]);
        pendingRef.current = false;
        setPending(false);
        return;
      }

      if (cmd === '/image') {
        if (parts[1] === 'clear') {
          setPendingImages([]);
          setMessages(prev => [...prev, {
            id: nextId(), role: 'command',
            content: 'Cleared all queued images.',
            timestamp: Date.now(),
          }]);
        } else if (pendingImages.length === 0) {
          setMessages(prev => [...prev, {
            id: nextId(), role: 'command',
            content: 'No images queued. Use the 📎 button to upload an image, or /image clear to clear.',
            timestamp: Date.now(),
          }]);
        } else {
          const list = pendingImages.map((img, i) =>
            `  ${i + 1}. ${formatBase64Size(img.data)} ${img.media_type}`
          ).join('\n');
          setMessages(prev => [...prev, {
            id: nextId(), role: 'command',
            content: 'Queued images:\n' + list + '\n\nUse /image clear to remove all images.',
            timestamp: Date.now(),
          }]);
        }
        pendingRef.current = false;
        setPending(false);
        return;
      }

      if (cmd === '/model') {
        setMessages(prev => [...prev, {
          id: nextId(), role: 'command',
          content: 'Model switching is not yet supported in the web UI. Restart with a different config to change models.',
          timestamp: Date.now(),
        }]);
        pendingRef.current = false;
        setPending(false);
        return;
      }
    }

    // Build prompt content blocks
    const blocks: { type: string; text?: string; source?: ImageSource }[] = [
      { type: 'text', text },
    ];
    for (const img of pendingImages) {
      blocks.push({ type: 'image', source: img });
    }

    // Build user message display
    let displayContent = text;
    if (pendingImages.length > 0) {
      displayContent += '\n' + pendingImages.map(img =>
        `[🖼 ${formatBase64Size(img.data)} ${img.media_type}]`
      ).join('\n');
    }

    setMessages(prev => [...prev, {
      id: nextId(),
      role: 'user',
      content: displayContent,
      timestamp: Date.now(),
    }]);

    // Clear pending images
    const images = pendingImages;
    setPendingImages([]);

    try {
      const resp = await ws.call('session/prompt', {
        sessionId: ws.sessionId,
        prompt: blocks,
      });

      // Finalize any remaining streaming content
      if (streamRef.current) {
        setMessages(prev => [...prev, {
          id: nextId(),
          role: 'assistant',
          content: streamRef.current,
          timestamp: Date.now(),
        }]);
        streamRef.current = '';
        setStreaming('');
      }

      if (resp.error) {
        setMessages(prev => [...prev, {
          id: nextId(),
          role: 'system',
          content: `Error: ${resp.error!.message}`,
          timestamp: Date.now(),
        }]);
      }
    } catch (err) {
      setMessages(prev => [...prev, {
        id: nextId(),
        role: 'system',
        content: `Error: ${String(err)}`,
        timestamp: Date.now(),
      }]);
    } finally {
      pendingRef.current = false;
      setPending(false);
    }
  }, [input, ws, pending, commands, contextTokens, maxTokens, pendingImages]);

  // Handle Enter to send, Shift+Enter for newline
  const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      sendPrompt();
    }
  }, [sendPrompt]);

  // Handle permission response
  const handlePermission = useCallback((optionId: string) => {
    if (!permissionDialog) return;
    ws.sendResponse(permissionDialog.id, {
      outcome: { type: 'selected', optionId },
    });
    setPermissionDialog(null);
  }, [permissionDialog, ws]);

  // Handle question response
  const handleQuestionAnswer = useCallback((answers: Record<string, string>) => {
    if (!questionDialog) return;
    ws.sendResponse(questionDialog.id, { answers });
    setQuestionDialog(null);
  }, [questionDialog, ws]);

  // Toggle tool expansion
  const toggleTool = useCallback((msgId: string) => {
    setMessages(prev => prev.map(m =>
      m.id === msgId && m.toolCall
        ? { ...m, toolCall: { ...m.toolCall, expanded: !m.toolCall.expanded } }
        : m
    ));
  }, []);

  return (
    <div className="app">
      <header className="header">
        <h1>Llamington</h1>
        <div className="header-right">
          {modelName && <span>{modelName}</span>}
          {ws.connected
            ? <span style={{ color: 'var(--success)' }}>● connected</span>
            : <span style={{ color: 'var(--warning)' }}>○ connecting...</span>
          }
        </div>
      </header>

      <div className="chat" ref={chatRef}>
        {messages.length === 0 && !streaming && (
          <div className="empty-state">
            <h2>Llamington</h2>
            <p>Type a message to start chatting with your AI agent.</p>
          </div>
        )}

        {messages.map(msg => (
          <div key={msg.id} className={`message ${msg.role}`}>
            {msg.toolCall ? (
              <>
                <div className="tool-header" onClick={() => toggleTool(msg.id)}>
                  <span className="tool-name">{msg.toolCall.title}</span>
                  <span className={`tool-status ${msg.toolCall.status}`}>
                    {msg.toolCall.status.replace('_', ' ')}
                  </span>
                  <span style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                    {msg.toolCall.expanded ? '▼' : '▶'}
                  </span>
                </div>
                {msg.toolCall.expanded && (
                  <div className="tool-body">
                    {msg.toolCall.rawInput && (
                      <pre>Input: {msg.toolCall.rawInput}</pre>
                    )}
                    {msg.toolCall.rawOutput && (
                      <pre>Output: {msg.toolCall.rawOutput}</pre>
                    )}
                  </div>
                )}
              </>
            ) : (
              msg.content
            )}
          </div>
        ))}

        {streaming && (
          <div className="message assistant">
            {streaming}
            <span className="streaming-cursor" />
          </div>
        )}
      </div>

      <div className="input-area">
        <input
          ref={fileRef}
          type="file"
          accept="image/*"
          onChange={handleImageUpload}
          style={{ display: 'none' }}
        />
        <button
          onClick={() => fileRef.current?.click()}
          disabled={pending || !ws.connected}
          title="Attach image"
          style={{ padding: '0 12px', fontSize: 18 }}
        >
          📎
        </button>
        <textarea
          ref={inputRef}
          value={input}
          onChange={e => setInput(e.target.value)}
          onKeyDown={handleKeyDown}
          placeholder={pending ? 'Waiting for response...' : 'Type a message... (Enter to send, Shift+Enter for newline)'}
          disabled={pending || !ws.connected}
          rows={1}
        />
        <button onClick={sendPrompt} disabled={pending || !ws.connected || !input.trim()}>
          Send
        </button>
      </div>

      <div className="status-bar">
        <span>
          {contextTokens > 0 ? `${contextTokens} / ${maxTokens} tokens` : ''}
          {pendingImages.length > 0 ? ` | ${pendingImages.length} image(s) queued` : ''}
        </span>
        <span>{ws.sessionId ? `session: ${ws.sessionId.slice(0, 8)}...` : ''}</span>
      </div>

      {/* Permission dialog */}
      {permissionDialog && (
        <div className="dialog-overlay" onClick={() => handlePermission('reject_once')}>
          <div className="dialog" onClick={e => e.stopPropagation()}>
            <h2>Permission Required</h2>
            <p>
              <strong>{permissionDialog.toolCall.name}</strong>
              {permissionDialog.toolCall.rawInput && (
                <pre style={{ marginTop: 8, fontSize: 12, opacity: 0.7 }}>
                  {permissionDialog.toolCall.rawInput}
                </pre>
              )}
            </p>
            <div className="dialog-actions">
              {permissionDialog.options.map(opt => (
                <button
                  key={opt.id}
                  className={opt.id === 'allow_once' ? 'primary' : ''}
                  onClick={() => handlePermission(opt.id)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* Question dialog */}
      {questionDialog && (
        <div className="dialog-overlay">
          <div className="dialog">
            {questionDialog.questions.map((q, qi) => (
              <div key={qi}>
                <h2>{q.header}</h2>
                <p>{q.question}</p>
                <div className="dialog-actions">
                  {q.options.map(opt => (
                    <button
                      key={opt.label}
                      onClick={() => {
                        const answers: Record<string, string> = {};
                        questionDialog.questions.forEach((qq, i) => {
                          answers[`q${i}`] = opt.label;
                        });
                        handleQuestionAnswer(answers);
                      }}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes}B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)}KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)}MB`;
}

function formatBase64Size(b64: string): string {
  // Base64 encodes 3 bytes into 4 chars, so size ≈ len * 3/4
  return formatSize(Math.round(b64.length * 0.75));
}
