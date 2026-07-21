// Message: renders one chat row. Tool calls become collapsible cards; text
// messages go through the Markdown renderer.

import { memo } from 'react';
import type { ChatMessage } from '../types';
import { Markdown } from './Markdown';
import { ToolDetails } from './ToolDetails';
import { shortenToolName } from '../toolRender';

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

  return (
    <div className="tool-card">
      <div className="tool-header" onClick={() => onToggle(msg.id)}>
        <span className="tool-icon">{icon}</span>
        <span className="tool-name">{shortenToolName(tc.title || tc.kind)}</span>
        <StatusBadge status={tc.status} />
        <span className="tool-chevron">{tc.expanded ? '▾' : '▸'}</span>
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
  msg, onToggle,
}: { msg: ChatMessage; onToggle: (id: string) => void }) {
  if (msg.role === 'tool') {
    return <ToolMessage msg={msg} onToggle={onToggle} />;
  }

  if (msg.role === 'system' || msg.role === 'command') {
    return <div className={`msg-row ${msg.role}`}><div className="msg-bubble">{msg.content}</div></div>;
  }

  return (
    <div className={`msg-row ${msg.role}`}>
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