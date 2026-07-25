// useFocusTrap: traps keyboard focus within a container element while active.
// Pressing Escape calls onEscape. On mount, focus moves to the first focusable
// element; on unmount, focus is restored to the previously focused element.

import { useEffect, useRef } from 'react';

const FOCUSABLE = [
  'a[href]', 'button:not([disabled])', 'input:not([disabled])',
  'textarea:not([disabled])', 'select:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

export function useFocusTrap(active: boolean, onEscape?: () => void) {
  const ref = useRef<HTMLDivElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!active) return;

    // Save the currently focused element so we can restore it on close.
    prevFocus.current = document.activeElement as HTMLElement | null;

    const el = ref.current;
    if (!el) return;

    // Focus the first focusable element inside the container.
    const first = el.querySelector<HTMLElement>(FOCUSABLE);
    if (first) first.focus();

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onEscape?.();
        return;
      }

      if (e.key !== 'Tab') return;

      const focusable = Array.from(
        el.querySelectorAll<HTMLElement>(FOCUSABLE),
      ).filter((f) => f.offsetParent !== null); // visible only

      if (focusable.length === 0) {
        e.preventDefault();
        return;
      }

      const first = focusable[0];
      const last = focusable[focusable.length - 1];

      if (e.shiftKey) {
        if (document.activeElement === first) {
          e.preventDefault();
          last.focus();
        }
      } else {
        if (document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };

    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('keydown', onKeyDown);
      // Restore focus to the element that was focused before the dialog opened.
      prevFocus.current?.focus();
    };
  }, [active, onEscape]);

  return ref;
}
