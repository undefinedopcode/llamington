// Message: renders one chat row. Tool calls become collapsible cards; text
// messages go through the Markdown renderer.

import { memo, useState } from 'react';
import type { ChatMessage } from '../types';
import { Markdown } from './Markdown';

const ROLE_LABEL: Record<string, string> = {
  user: 'You',
  assistant: 'Llamington',
  system: 'system',
  command: 'command',
};

function StatusBadge({ status }: { status: string }) {
  return <span className={`tool-status ${status}`}>{status.replace('_', ' ')}</span>;
}

const ToolMessage = memo(function ToolMessage({
  msg, onToggle,
}: { msg: ChatMessage; onToggle: (id: string) => void }) {
  const tc = msg.toolCall!;
  const kindIcon: Record<string, string> = {
    read: '📖', edit: '✎', delete: '✕', execute: '▶', fetch: '↯', search: '⌕', other: '⚙',
  };
  const icon = kindIcon[tc.kind] || '⚙';

  // Try to render the output as markdown if it looks like text; otherwise pre.
  const outputIsText = !!tc.rawOutput && !startsWithBraceOrBracket(tc.rawOutput);

  return (
    <div className="tool-card">
      <div className="tool-header" onClick={() => onToggle(msg.id)}>
        <span className="tool-icon">{icon}</span>
        <span className="tool-name">{tc.title || tc.kind}</span>
        <StatusBadge status={tc.status} />
        <span className="tool-chevron">{tc.expanded ? '▾' : '▸'}</span>
      </div>
      {tc.expanded && (
        <div className="tool-body">
          {tc.rawInput && (
            <div className="tool-section">
              <div className="tool-section-label">Input</div>
              <pre className="tool-pre">{tc.rawInput}</pre>
            </div>
          )}
          {tc.rawOutput && (
            <div className="tool-section">
              <div className="tool-section-label">Output</div>
              {outputIsText
                ? <Markdown content={tc.rawOutput} />
                : <pre className="tool-pre">{tc.rawOutput}</pre>}
            </div>
          )}
        </div>
      )}
    </div>
  );
});

function startsWithBraceOrBracket(s: unknown): boolean {
  if (typeof s !== 'string') return false;
  const t = s.trimStart();
  return t.startsWith('{') || t.startsWith('[');
}

export const Message = memo(function Message({
  msg, onToggle,
}: { msg: ChatMessage; onToggle: (id: string) => void }) {
  if (msg.role === 'tool') {
    return <ToolMessage msg={msg} onToggle={onToggle} />;
  }

  if (msg.role === 'system' || msg.role === 'command') {
    return <div className={`msg-row ${msg.role}`}><div className="msg-bubble">{msg.content}</div></div>;
  }

  const isUser = msg.role === 'user';
  return (
    <div className={`msg-row ${msg.role}`}>
      <div className="msg-avatar">{isUser ? '🧑' : '🦙'}</div>
      <div className="msg-main">
        <div className="msg-meta">{ROLE_LABEL[msg.role]}</div>
        <div className="msg-bubble">
          {msg.images && msg.images.map((img, i) => (
            <img key={i} className="msg-image"
              src={`data:${img.media_type};base64,${img.data}`}
              alt="attachment" />
          ))}
          <Markdown content={msg.content || (msg.streaming ? '…' : '')} />
          {msg.streaming && <span className="streaming-cursor" />}
        </div>
      </div>
    </div>
  );
});