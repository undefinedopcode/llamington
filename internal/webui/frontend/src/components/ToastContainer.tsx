// ToastContainer: renders a stack of toast notifications in the bottom-right
// corner. Each toast auto-dismisses; clicking one dismisses it immediately.

import { memo } from 'react';
import type { Toast } from '../useToast';

interface Props {
  toasts: Toast[];
  onDismiss: (id: number) => void;
}

const KIND_ICON: Record<Toast['kind'], string> = {
  info: 'ℹ',
  error: '⚠',
  success: '✓',
};

export const ToastContainer = memo(function ToastContainer({ toasts, onDismiss }: Props) {
  if (toasts.length === 0) return null;

  return (
    <div className="toast-container" aria-live="polite" aria-label="Notifications">
      {toasts.map(t => (
        <div
          key={t.id}
          className={`toast toast-${t.kind}`}
          role="status"
          onClick={() => onDismiss(t.id)}
        >
          <span className="toast-icon">{KIND_ICON[t.kind]}</span>
          <span className="toast-msg">{t.message}</span>
        </div>
      ))}
    </div>
  );
});
