// useToast: a lightweight toast notification queue. Toasts auto-dismiss after
// a configurable duration. Used for transient errors and status messages
// instead of injecting system messages into the chat.

import { useCallback, useState } from 'react';

export interface Toast {
  id: number;
  message: string;
  kind: 'info' | 'error' | 'success';
}

let nextToastId = 0;

export function useToast() {
  const [toasts, setToasts] = useState<Toast[]>([]);

  const addToast = useCallback((message: string, kind: Toast['kind'] = 'info', durationMs = 5000) => {
    const id = ++nextToastId;
    setToasts(prev => [...prev, { id, message, kind }]);
    if (durationMs > 0) {
      setTimeout(() => {
        setToasts(prev => prev.filter(t => t.id !== id));
      }, durationMs);
    }
  }, []);

  const dismissToast = useCallback((id: number) => {
    setToasts(prev => prev.filter(t => t.id !== id));
  }, []);

  return { toasts, addToast, dismissToast };
}
