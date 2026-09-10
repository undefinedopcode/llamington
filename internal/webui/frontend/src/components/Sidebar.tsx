// Sidebar: chat history (sourced from transcript sessions via session/list,
// the same store /resume uses) with new-chat, switch, and theme toggle.

import { memo } from 'react';
import type { SessionSummary } from '../types';
import lamingtonLogo from '../assets/lamington.svg';

interface Props {
  sessions: SessionSummary[];
  activeId: string | null;
  connected: boolean;
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
  onExport: () => void;
  hasMessages: boolean;
  // open reflects the mobile slide-in state. On >=720px viewports the sidebar is
  // always visible (CSS grid column); the class is a no-op there. Below 720px
  // the sidebar is off-canvas unless `open` is true.
  open?: boolean;
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  const now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  const opts: Intl.DateTimeFormatOptions = sameDay
    ? { hour: '2-digit', minute: '2-digit' }
    : { month: 'short', day: '2-digit', hour: '2-digit', minute: '2-digit' };
  return d.toLocaleString(undefined, opts);
}

export const Sidebar = memo(function Sidebar({
  sessions, activeId, connected, theme, onToggleTheme, onSelect, onNew, onDelete, onExport, hasMessages, open,
}: Props) {
  return (
    <aside className={`sidebar${open ? ' open' : ''}`}>
      <div className="sidebar-top">
        <div className="brand">
          <img className="brand-logo" src={lamingtonLogo} alt="Llamington" />
          <span className="brand-name">Llamington</span>
        </div>
        <button className="new-chat-btn" onClick={onNew} title="New chat">
          + New chat
        </button>
      </div>

      <div className="conv-list">
        {sessions.length === 0 && (
          <div className="conv-empty">No conversations yet</div>
        )}
        {sessions.map((s, i) => {
          // Hide empty ("New chat") sessions except the first/newest one. The
          // server already excludes the current live session and sorts newest
          // first, so empty entries are abandoned new-chats; keeping only the
          // top one avoids a pile-up of bare "New chat" rows.
          if (!s.preview && i > 0) return null;
          const label = s.preview || 'New chat';
          return (
          <div
            key={s.id}
            className={`conv-item ${s.id === activeId ? 'active' : ''}`}
            onClick={() => onSelect(s.id)}
            title={label}
          >
            <span className="conv-time">{formatTime(s.startTime)}</span>
            <span className="conv-title">{label}</span>
            <button
              className="conv-delete"
              onClick={(e) => { e.stopPropagation(); onDelete(s.id); }}
              title="Delete conversation"
              aria-label="Delete conversation"
            >×</button>
          </div>
          );
        })}
      </div>

      <div className="sidebar-bottom">
        <span className={`conn-dot ${connected ? 'on' : 'off'}`}>
          {connected ? '● connected' : '○ disconnected'}
        </span>
        <div className="sidebar-actions">
          {hasMessages && (
            <button
              className="export-btn"
              onClick={onExport}
              title="Export conversation as markdown"
              aria-label="Export conversation"
            >↓</button>
          )}
          <a
            className="theme-toggle"
            href="/rpg"
            title="RPG mode"
            aria-label="Open RPG mode"
          >⚔</a>
          <button
            className="theme-toggle"
            onClick={onToggleTheme}
            title={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
            aria-label="Toggle color theme"
          >
            {theme === 'dark' ? '☀' : '☾'}
          </button>
        </div>
      </div>
    </aside>
  );
});