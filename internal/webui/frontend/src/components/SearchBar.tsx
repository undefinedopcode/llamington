// SearchBar: an inline search bar for filtering/highlighting conversation
// messages. Opens with Ctrl+F / Cmd+F. Enter jumps to the next match;
// Shift+Enter jumps to the previous. Escape closes the bar.

import { memo, useEffect, useRef } from 'react';

interface Props {
  query: string;
  onChange: (q: string) => void;
  onClose: () => void;
  matchCount: number;
  activeMatch: number;
  onNext: () => void;
  onPrev: () => void;
}

export const SearchBar = memo(function SearchBar({
  query, onChange, onClose, matchCount, activeMatch, onNext, onPrev,
}: Props) {
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') { e.preventDefault(); onClose(); }
    if (e.key === 'Enter') {
      e.preventDefault();
      if (e.shiftKey) onPrev();
      else onNext();
    }
  };

  return (
    <div className="search-bar">
      <input
        ref={inputRef}
        className="search-input"
        type="text"
        value={query}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={onKeyDown}
        placeholder="Search conversation…"
        aria-label="Search conversation"
      />
      {query && (
        <span className="search-count">
          {matchCount > 0 ? `${activeMatch + 1}/${matchCount}` : '0/0'}
        </span>
      )}
      <button className="search-btn" onClick={onPrev} title="Previous match (Shift+Enter)" aria-label="Previous match">↑</button>
      <button className="search-btn" onClick={onNext} title="Next match (Enter)" aria-label="Next match">↓</button>
      <button className="search-btn" onClick={onClose} title="Close search (Escape)" aria-label="Close search">×</button>
    </div>
  );
});
