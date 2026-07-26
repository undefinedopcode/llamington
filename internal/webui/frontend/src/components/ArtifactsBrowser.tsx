// ArtifactsBrowser: a modal overlay listing project artifacts by recency.
// Each row shows the title, created date, tags, and scope, plus two actions:
// "Open" (opens the artifact at /artifact/<uuid> in a new tab) and "Insert"
// (inserts a markdown reference link into the composer).

import { memo, useEffect, useRef, useState } from 'react';
import type { ArtifactInfo } from '../types';
import { useFocusTrap } from '../useFocusTrap';

interface Props {
  artifacts: ArtifactInfo[];
  loading: boolean;
  error?: string;
  onClose: () => void;
  onInsert: (uuid: string, title: string) => void;
}

function formatCreated(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  const now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  const opts: Intl.DateTimeFormatOptions = sameDay
    ? { hour: '2-digit', minute: '2-digit' }
    : { month: 'short', day: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' };
  return d.toLocaleString(undefined, opts);
}

export const ArtifactsBrowser = memo(function ArtifactsBrowser({
  artifacts, loading, error, onClose, onInsert,
}: Props) {
  const trapRef = useFocusTrap(true, onClose);
  const [query, setQuery] = useState('');
  const searchRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    searchRef.current?.focus();
  }, []);

  // Escape closes; stop propagation so the global Ctrl+F shortcut doesn't
  // fight the browser list's own filtering.
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') { e.preventDefault(); onClose(); }
  };

  const q = query.trim().toLowerCase();
  const filtered = q
    ? artifacts.filter(a =>
        a.title.toLowerCase().includes(q) ||
        (a.tags ?? []).some(t => t.toLowerCase().includes(q)))
    : artifacts;

  return (
    <div className="dialog-overlay" onClick={onClose}>
      <div
        className="dialog artifacts-browser"
        ref={trapRef}
        role="dialog"
        aria-modal="true"
        aria-label="Artifacts"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
      >
        <div className="artifacts-header">
          <h2>Artifacts</h2>
          <button className="dialog-close" onClick={onClose} title="Close (Escape)" aria-label="Close">×</button>
        </div>

        <input
          ref={searchRef}
          className="artifacts-search"
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Filter by title or tag…"
          aria-label="Filter artifacts"
        />

        <div className="artifacts-list">
          {loading && <div className="artifacts-empty">Loading…</div>}
          {!loading && error && <div className="artifacts-empty artifacts-error">{error}</div>}
          {!loading && !error && filtered.length === 0 && (
            <div className="artifacts-empty">
              {artifacts.length === 0 ? 'No artifacts yet.' : 'No matching artifacts.'}
            </div>
          )}
          {!loading && !error && filtered.map(a => (
            <div className="artifact-row" key={a.uuid}>
              <div className="artifact-main">
                <span className="artifact-title">{a.title}</span>
                <div className="artifact-meta">
                  <span className="artifact-date">{formatCreated(a.createdAt)}</span>
                  <span className={`artifact-scope scope-${a.scope}`}>{a.scope}</span>
                  {(a.tags ?? []).map(t => (
                    <span className="artifact-tag" key={t}>{t}</span>
                  ))}
                </div>
              </div>
              <div className="artifact-actions">
                <button
                  className="artifact-btn"
                  onClick={() => window.open(`/artifact/${a.uuid}`, '_blank', 'noopener,noreferrer')}
                  title="Open in a new tab"
                >Open</button>
                <button
                  className="artifact-btn primary"
                  onClick={() => { onInsert(a.uuid, a.title); onClose(); }}
                  title="Insert a reference link into the composer"
                >Insert</button>
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
});