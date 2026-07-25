// ConfirmDialog: a simple confirmation modal with a message and two buttons.
// Used for destructive actions like "New chat" to prevent accidental data loss.

import { memo } from 'react';
import { useFocusTrap } from '../useFocusTrap';

interface Props {
  title: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
  onConfirm: () => void;
  onCancel: () => void;
}

export const ConfirmDialog = memo(function ConfirmDialog({
  title, message, confirmLabel = 'Confirm', cancelLabel = 'Cancel',
  onConfirm, onCancel,
}: Props) {
  const trapRef = useFocusTrap(true, onCancel);

  return (
    <div className="dialog-overlay">
      <div className="dialog" ref={trapRef} role="alertdialog" aria-modal="true" aria-label={title}>
        <h2>{title}</h2>
        <p>{message}</p>
        <div className="dialog-actions">
          <button onClick={onCancel}>{cancelLabel}</button>
          <button className="primary" onClick={onConfirm}>{confirmLabel}</button>
        </div>
      </div>
    </div>
  );
});
