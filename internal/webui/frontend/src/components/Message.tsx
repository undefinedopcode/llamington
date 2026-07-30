// Message: renders one chat row. Tool calls become collapsible cards; text
// messages go through the Markdown renderer.

import { memo, useEffect, useMemo, useRef, useState } from 'react';
import type { ChatMessage } from '../types';
import { Markdown } from './Markdown';
import { ToolDetails } from './ToolDetails';
import { useSearchHighlight } from '../useSearchHighlight';
import { shortenToolName, toolSummary } from '../toolRender';

const ROLE_LABEL: Record<string, string> = {
  user: 'You',
  assistant: 'Llamington',
  system: 'system',
  command: 'command',
};

const IconCopy = () => (
  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <rect x="9" y="9" width="11" height="11" rx="2" />
    <path d="M5 15V5a2 2 0 0 1 2-2h8" />
  </svg>
);
const IconEdit = () => (
  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <path d="M17 3a2.8 2.8 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z" />
  </svg>
);
const IconRegenerate = () => (
  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <path d="M1 4v6h6M23 20v-6h-6" />
    <path d="M20.5 9A9 9 0 0 0 5.6 5.6L1 10m22 4-4.6 4.4A9 9 0 0 1 3.5 15" />
  </svg>
);
const IconCheck = () => (
  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <path d="M5 12.5 10 17.5 19.5 6.5" />
  </svg>
);

// Copies the raw message text (markdown source, as sent by the agent).
function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    });
  };
  return (
    <button className="msg-copy" onClick={copy} title={copied ? 'Copied' : 'Copy message'} aria-label="Copy message">
      {copied ? <IconCheck /> : <IconCopy />}
    </button>
  );
}

const ToolMessage = memo(function ToolMessage({
  msg, onToggle,
}: { msg: ChatMessage; onToggle: (id: string) => void }) {
  const tc = msg.toolCall!;
  const verb = shortenToolName(tc.title || tc.kind);
  const summary = useMemo(() => toolSummary(tc), [tc.title, tc.rawInput, tc.rawOutput]);
  const failed = tc.status === 'failed';
  // Completed is the expected outcome — surface a status marker only while a
  // call is still running (pulsing dot) or when it failed (persistent red dot).
  const showDot = tc.status !== 'completed';
  const hasStat = summary.adds != null && ((summary.adds ?? 0) > 0 || (summary.dels ?? 0) > 0);

  return (
    <div className="tool-card">
      <div
        className={`tool-header${failed ? ' failed' : ''}${tc.expanded ? ' open' : ''}`}
        onClick={() => onToggle(msg.id)}
        role="button"
        aria-expanded={tc.expanded}
      >
        {showDot && <span className={`tool-dot ${tc.status}`} aria-hidden />}
        <span className="tool-verb">{verb}</span>
        {summary.text && <span className="tool-summary">{summary.text}</span>}
        {hasStat && (
          <span className="tool-diffstat">
            {(summary.adds ?? 0) > 0 && <span className="ds-add">+{summary.adds}</span>}
            {(summary.dels ?? 0) > 0 && <span className="ds-del">−{summary.dels}</span>}
          </span>
        )}
        <span className="tool-chevron" aria-hidden>{tc.expanded ? '⌃' : '⌄'}</span>
      </div>
      {tc.expanded && (
        <div className="tool-body">
          <ToolDetails tc={tc} />
        </div>
      )}
    </div>
  );
});

export const Message = memo(function Message({
  msg, prevRole, onToggle, onEdit, onRegenerate,
  searchQuery, searchActivePos, searchMatchPositions,
}: {
  msg: ChatMessage;
  prevRole?: string;
  onToggle: (id: string) => void;
  onEdit?: (id: string, content: string) => void;
  onRegenerate?: (id: string) => void;
  // In-conversation search highlight (Ctrl+F). searchQuery is the active query
  // (empty string when search is closed). searchMatchPositions are the char
  // offsets of every match within this message's content; searchActivePos is
  // the offset of the currently-active match (or -1 if none in this message).
  searchQuery?: string;
  searchActivePos?: number;
  searchMatchPositions?: number[];
}) {
  if (msg.role === 'tool') {
    return <ToolMessage msg={msg} onToggle={onToggle} />;
  }

  if (msg.role === 'system' || msg.role === 'command') {
    return <div className={`msg-row ${msg.role}`}><div className="msg-bubble">{msg.content}</div></div>;
  }

  // Show the speaker label only when it changes — repeating "Llamington" on
  // every consecutive assistant turn is noise.
  const showMeta = msg.role !== prevRole;
  const bubbleRef = useRef<HTMLDivElement>(null);
  useSearchHighlight(bubbleRef, msg.content, searchQuery ?? '', searchMatchPositions ?? [], searchActivePos ?? -1);

  return (
    <div className={`msg-row ${msg.role}`}>
      <div className="msg-main">
        {showMeta && <div className="msg-meta">{ROLE_LABEL[msg.role]}</div>}
        <div className="msg-bubble" ref={bubbleRef}>
          {msg.images && msg.images.map((img, i) => (
            <img key={i} className="msg-image"
              src={`data:${img.media_type};base64,${img.data}`}
              alt="attachment" />
          ))}
          <Markdown content={msg.content || (msg.streaming ? '…' : '')} />
          {msg.streaming && <span className="streaming-cursor" role="status" aria-label="Generating response" />}
        </div>
        {!msg.streaming && msg.content && (
          <div className="msg-actions">
            {msg.role === 'user' && onEdit && (
              <button className="msg-copy" onClick={() => onEdit(msg.id, msg.content)} title="Edit message" aria-label="Edit message">
                <IconEdit />
              </button>
            )}
            {msg.role === 'assistant' && onRegenerate && (
              <button className="msg-copy" onClick={() => onRegenerate(msg.id)} title="Regenerate response" aria-label="Regenerate response">
                <IconRegenerate />
              </button>
            )}
            <CopyButton text={msg.content} />
          </div>
        )}
      </div>
    </div>
  );
});