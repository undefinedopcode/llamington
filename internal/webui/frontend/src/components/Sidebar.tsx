// Sidebar: chat history with new-chat, switch, delete, and theme toggle.

import { memo } from 'react';
import type { Conversation } from '../types';

interface Props {
  conversations: Conversation[];
  activeId: string | null;
  connected: boolean;
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
}

export const Sidebar = memo(function Sidebar({
  conversations, activeId, connected, theme, onToggleTheme, onSelect, onNew, onDelete,
}: Props) {
  return (
    <aside className="sidebar">
      <div className="sidebar-top">
        <div className="brand">
          <span className="brand-logo">🍪</span>
          <span className="brand-name">Llamington</span>
        </div>
        <button className="new-chat-btn" onClick={onNew} title="New chat">
          + New chat
        </button>
      </div>

      <div className="conv-list">
        {conversations.length === 0 && (
          <div className="conv-empty">No conversations yet</div>
        )}
        {conversations.map(c => (
          <div
            key={c.id}
            className={`conv-item ${c.id === activeId ? 'active' : ''}`}
            onClick={() => onSelect(c.id)}
          >
            <span className="conv-title">{c.title || 'New chat'}</span>
            <button
              className="conv-delete"
              title="Delete conversation"
              onClick={(e) => { e.stopPropagation(); onDelete(c.id); }}
            >
              ✕
            </button>
          </div>
        ))}
      </div>

      <div className="sidebar-bottom">
        <span className={`conn-dot ${connected ? 'on' : 'off'}`}>
          {connected ? '● connected' : '○ disconnected'}
        </span>
        <button
          className="theme-toggle"
          onClick={onToggleTheme}
          title={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
          aria-label="Toggle color theme"
        >
          {theme === 'dark' ? '☀' : '☾'}
        </button>
      </div>
    </aside>
  );
});