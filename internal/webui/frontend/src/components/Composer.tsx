// Composer: auto-growing textarea with image attach + send button, plus a
// slash-command menu that opens when the message starts with "/".

import { memo, useEffect, useRef, useState } from 'react';
import type { ImageSource, SlashCommand } from '../types';

interface Props {
  value: string;
  onChange: (v: string) => void;
  onSend: () => void;
  onStop: () => void;
  disabled: boolean;
  pending: boolean;
  commands: SlashCommand[];
  pendingImages: ImageSource[];
  onAttachImage: (img: ImageSource) => void;
  onClearImages: () => void;
  /** Previously sent messages for Up/Down history navigation. */
  history: string[];
}

// Monochrome inline icons — inherit currentColor, no emoji rendering quirks.
const IconAttach = () => (
  <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <path d="M21 11.5 12.5 20a5 5 0 0 1-7-7l8.5-8.5a3.3 3.3 0 0 1 4.7 4.7l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8" />
  </svg>
);
const IconSend = () => (
  <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <path d="M4 12h15M13 6l6 6-6 6" />
  </svg>
);
const IconStop = () => (
  <svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor" aria-hidden>
    <rect x="6" y="6" width="12" height="12" rx="2.5" />
  </svg>
);

// Client-handled commands (see App.sendPrompt). Surfaced in the menu so they're
// discoverable alongside the agent's own commands.
const BUILTINS: SlashCommand[] = [
  { name: 'help', description: 'List available commands' },
  { name: 'clear', description: 'Clear the current conversation' },
  { name: 'context', description: 'Show context token usage' },
];

export const Composer = memo(function Composer({
  value, onChange, onSend, onStop, disabled, pending, commands, pendingImages, onAttachImage, onClearImages, history,
}: Props) {
  const taRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const [sel, setSel] = useState(0);
  const [dismissed, setDismissed] = useState(false);
  const [dragOver, setDragOver] = useState(false);
  const histIdx = useRef(-1); // -1 = not navigating history
  const savedInput = useRef(''); // what was typed before navigating history

  // Auto-grow.
  useEffect(() => {
    const ta = taRef.current;
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = Math.min(ta.scrollHeight, 220) + 'px';
  }, [value]);

  // Slash menu: open while typing the command token (leading "/", no space yet).
  const all = [...commands, ...BUILTINS.filter(b => !commands.some(c => c.name === b.name))];
  const query = value.startsWith('/') && !value.includes(' ') ? value.slice(1).toLowerCase() : null;
  const filtered = query !== null ? all.filter(c => c.name.toLowerCase().startsWith(query)) : [];
  const menuOpen = !dismissed && filtered.length > 0;
  const selIdx = Math.min(sel, filtered.length - 1);

  const accept = (cmd: SlashCommand) => {
    onChange(`/${cmd.name} `);
    setDismissed(false);
    setSel(0);
    taRef.current?.focus();
  };

  const change = (v: string) => {
    onChange(v);
    setSel(0);
    if (dismissed) setDismissed(false);
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (menuOpen) {
      if (e.key === 'ArrowDown') { e.preventDefault(); setSel(s => (s + 1) % filtered.length); return; }
      if (e.key === 'ArrowUp') { e.preventDefault(); setSel(s => (s - 1 + filtered.length) % filtered.length); return; }
      if (e.key === 'Escape') { e.preventDefault(); setDismissed(true); return; }
      if ((e.key === 'Enter' && !e.shiftKey) || e.key === 'Tab') {
        e.preventDefault();
        accept(filtered[selIdx]);
        return;
      }
    }

    // Input history navigation: Up/Down when the textarea is empty or at the
    // start/end of its content, cycle through previously sent messages.
    if (e.key === 'ArrowUp' && !e.shiftKey && history.length > 0) {
      const ta = taRef.current;
      if (!ta) return;
      const atStart = ta.selectionStart === 0 && ta.selectionEnd === 0;
      if (atStart || histIdx.current >= 0) {
        e.preventDefault();
        if (histIdx.current < 0) {
          savedInput.current = value;
          histIdx.current = history.length - 1;
        } else if (histIdx.current > 0) {
          histIdx.current--;
        }
        onChange(history[histIdx.current]);
        return;
      }
    }
    if (e.key === 'ArrowDown' && !e.shiftKey && histIdx.current >= 0) {
      const ta = taRef.current;
      if (!ta) return;
      const atEnd = ta.selectionStart === ta.value.length && ta.selectionEnd === ta.value.length;
      if (atEnd) {
        e.preventDefault();
        if (histIdx.current < history.length - 1) {
          histIdx.current++;
          onChange(history[histIdx.current]);
        } else {
          // Past the end: restore the saved input.
          histIdx.current = -1;
          onChange(savedInput.current);
          savedInput.current = '';
        }
        return;
      }
    }

    // Any other key resets history navigation.
    if (histIdx.current >= 0 && e.key !== 'Shift' && e.key !== 'Control' && e.key !== 'Alt' && e.key !== 'Meta') {
      histIdx.current = -1;
      savedInput.current = '';
    }

    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      // Reset history navigation on send.
      histIdx.current = -1;
      savedInput.current = '';
      onSend();
    }
  };

  const onFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    readImageFile(file);
    if (fileRef.current) fileRef.current.value = '';
  };

  const readImageFile = (file: File) => {
    if (!file.type.startsWith('image/')) return;
    const reader = new FileReader();
    reader.onload = () => {
      const m = String(reader.result).match(/^data:(image\/[\w+]+);base64,(.+)$/);
      if (m) onAttachImage({ type: 'base64', media_type: m[1], data: m[2] });
    };
    reader.readAsDataURL(file);
  };

  // Drag-and-drop handlers.
  const onDragOver = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    if (!disabled) setDragOver(true);
  };
  const onDragLeave = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setDragOver(false);
  };
  const onDrop = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setDragOver(false);
    if (disabled) return;
    const files = e.dataTransfer.files;
    for (let i = 0; i < files.length; i++) {
      readImageFile(files[i]);
    }
  };

  return (
    <div
      className={`composer${dragOver ? ' drag-over' : ''}`}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
    >
      {dragOver && <div className="drop-zone">Drop images here</div>}
      {pendingImages.length > 0 && (
        <div className="attach-strip">
          {pendingImages.map((img, i) => (
            <span key={i} className="attach-pill">
              🖼 {img.media_type.split('/')[1]} · {formatBase64Size(img.data)}
            </span>
          ))}
          <button className="attach-clear" onClick={onClearImages}>clear</button>
        </div>
      )}

      {menuOpen && (
        <div className="slash-menu" role="listbox">
          {filtered.map((c, i) => (
            <div
              key={c.name}
              role="option"
              aria-selected={i === selIdx}
              className={`slash-item${i === selIdx ? ' active' : ''}`}
              onMouseDown={(e) => { e.preventDefault(); accept(c); }}
              onMouseEnter={() => setSel(i)}
            >
              <span className="slash-name">/{c.name}{c.args ? ' ' + c.args : ''}</span>
              {c.description && <span className="slash-desc">{c.description}</span>}
            </div>
          ))}
        </div>
      )}

      <input ref={fileRef} type="file" accept="image/*" onChange={onFile} hidden />
      <div className="composer-row">
        <button className="icon-btn" onClick={() => fileRef.current?.click()} title="Attach image" disabled={disabled}>
          <IconAttach />
        </button>
        <textarea
          ref={taRef}
          value={value}
          onChange={(e) => change(e.target.value)}
          onKeyDown={onKeyDown}
          placeholder={pending ? 'Waiting for response…' : 'Message Llamington…  (Enter to send, Shift+Enter for newline, / for commands)'}
          disabled={disabled}
          rows={1}
        />
        {pending ? (
          <button className="send-btn stop" onClick={onStop} title="Stop generating">
            <IconStop />
          </button>
        ) : (
          <button className="send-btn" onClick={onSend} disabled={disabled || !value.trim()} title="Send">
            <IconSend />
          </button>
        )}
      </div>
    </div>
  );
});

function formatBase64Size(b64: string): string {
  const bytes = Math.round(b64.length * 0.75);
  if (bytes < 1024) return `${bytes}B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)}KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)}MB`;
}
