// useTheme: persisted light/dark theme toggle.
// Stores the choice in localStorage and reflects it onto <html data-theme>
// so the CSS variable blocks (:root dark default, [data-theme="light"]) apply.
// On first visit (no stored preference), respects the OS prefers-color-scheme
// media query.

import { useCallback, useEffect, useState } from 'react';

export type Theme = 'dark' | 'light';

const KEY = 'llamington.theme.v1';

function systemPrefers(): Theme {
  try {
    if (window.matchMedia('(prefers-color-scheme: light)').matches) return 'light';
  } catch { /* matchMedia not available */ }
  return 'dark';
}

function readStored(): Theme {
  try {
    const v = localStorage.getItem(KEY);
    if (v === 'light' || v === 'dark') return v;
  } catch { /* storage disabled — best effort */ }
  // No stored preference: respect the OS setting.
  return systemPrefers();
}

function apply(theme: Theme): void {
  const el = document.documentElement;
  if (theme === 'light') el.setAttribute('data-theme', 'light');
  else el.removeAttribute('data-theme');
}

export function useTheme() {
  const [theme, setTheme] = useState<Theme>(readStored);

  // Apply on mount and whenever it changes.
  useEffect(() => {
    apply(theme);
    try { localStorage.setItem(KEY, theme); } catch { /* ignore */ }
  }, [theme]);

  const toggle = useCallback(() => {
    setTheme((t) => (t === 'dark' ? 'light' : 'dark'));
  }, []);

  return { theme, toggle };
}