// Composer: auto-growing textarea with image attach + send button.

import { memo, useEffect, useRef } from 'react';
import type { ImageSource } from '../types';

interface Props {
  value: string;
  onChange: (v: string) => void;
  onSend: () => void;
  disabled: boolean;
  pending: boolean;
  pendingImages: ImageSource[];
  onAttachImage: (img: ImageSource) => void;
  onClearImages: () => void;
}

export const Composer = memo(function Composer({
  value, onChange, onSend, disabled, pending, pendingImages, onAttachImage, onClearImages,
}: Props) {
  const taRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);

  // Auto-grow.
  useEffect(() => {
    const ta = taRef.current;
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = Math.min(ta.scrollHeight, 220) + 'px';
  }, [value]);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      onSend();
    }
  };

  const onFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      const m = String(reader.result).match(/^data:(image\/[\w+]+);base64,(.+)$/);
      if (m) onAttachImage({ type: 'base64', media_type: m[1], data: m[2] });
    };
    reader.readAsDataURL(file);
    if (fileRef.current) fileRef.current.value = '';
  };

  return (
    <div className="composer">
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
      <input ref={fileRef} type="file" accept="image/*" onChange={onFile} hidden />
      <div className="composer-row">
        <button className="icon-btn" onClick={() => fileRef.current?.click()} title="Attach image" disabled={disabled}>
          📎
        </button>
        <textarea
          ref={taRef}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={onKeyDown}
          placeholder={pending ? 'Waiting for response…' : 'Message Llamington…  (Enter to send, Shift+Enter for newline)'}
          disabled={disabled}
          rows={1}
        />
        <button className="send-btn" onClick={onSend} disabled={disabled || !value.trim()} title="Send">
          {pending ? '…' : '➤'}
        </button>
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