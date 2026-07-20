import { memo } from 'react';
import type { ChatMessage } from '../types';
import { Markdown } from './Markdown';
import { ToolCard } from './Message';

interface AssistantTurnProps {
  messages: ChatMessage[];
  onToggle: (id: string) => void;
}

export const AssistantTurn = memo(function AssistantTurn({
  messages, onToggle,
}: AssistantTurnProps) {
  return (
    <div className="msg-row assistant">
      <div className="msg-avatar">🍪</div>
      <div className="msg-main">
        <div className="msg-meta">Llamington</div>
        <div className="msg-stack">
          {messages.map(msg => {
            if (msg.role === 'assistant') {
              return (
                <div key={msg.id} className="msg-bubble">
                  {msg.images && msg.images.map((img, i) => (
                    <img key={i} className="msg-image"
                      src={`data:${img.media_type};base64,${img.data}`}
                      alt="attachment" />
                  ))}
                  <Markdown content={msg.content || (msg.streaming ? '…' : '')} />
                  {msg.streaming && <span className="streaming-cursor" />}
                </div>
              );
            }
            if (msg.role === 'tool') {
              return <ToolCard key={msg.id} msg={msg} onToggle={onToggle} />;
            }
            return null;
          })}
        </div>
      </div>
    </div>
  );
});
