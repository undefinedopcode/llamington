// useKeyboardShortcuts: global keyboard shortcut handler.
// Listens for key combinations and invokes callbacks. Handles both
// Ctrl (Windows/Linux) and Cmd (macOS) modifiers.
// Shortcuts are stored in a ref so the effect only registers once.

import { useEffect, useRef } from 'react';

export interface Shortcut {
  key: string;
  ctrlOrCmd: boolean;
  shift?: boolean;
  handler: () => void;
}

export function useKeyboardShortcuts(shortcuts: Shortcut[]) {
  const ref = useRef(shortcuts);
  ref.current = shortcuts;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      for (const s of ref.current) {
        if (
          e.key.toLowerCase() === s.key.toLowerCase() &&
          mod === s.ctrlOrCmd &&
          !!e.shiftKey === !!s.shift
        ) {
          e.preventDefault();
          s.handler();
          return;
        }
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, []);
}
