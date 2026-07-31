// useSearchHighlight: highlights in-conversation search matches (Ctrl+F)
// inside a rendered message bubble and scrolls the active match into view.
//
// The search is computed against the raw message content (markdown source) in
// App.tsx, but the DOM renders parsed markdown — so char offsets from the
// source don't map 1:1 to text-node positions. Instead we find every
// case-insensitive occurrence of the query in the rendered text nodes and
// treat the Nth occurrence as the "active" one, where N is the index of
// searchActivePos within searchMatchPositions. This keeps the visible
// highlight count consistent with the N/M counter in the search bar, which is
// what the user perceives.
//
// We operate directly on Text nodes via TreeWalker so we don't disturb React's
// virtual DOM ownership of element nodes. Highlights are applied by splitting
// text nodes and wrapping matches in <mark class="search-hit">. On cleanup
// (or when the query changes) the marks are unwrapped back to plain text.

import { useEffect, useRef } from 'react';

const HIT_CLASS = 'search-hit';
const ACTIVE_CLASS = 'search-hit-active';

export function useSearchHighlight(
  bubbleRef: React.RefObject<HTMLDivElement | null>,
  content: string,
  query: string,
  matchPositions: number[],
  activePos: number,
) {
  // Keep the latest params in a ref so the DOM effect can re-run without needing
  // them in its dependency array (which would re-run on every keystroke even
  // when the rendered DOM hasn't changed yet).
  const paramsRef = useRef({ content, query, matchPositions, activePos });
  paramsRef.current = { content, query, matchPositions, activePos };

  useEffect(() => {
    const bubble = bubbleRef.current;
    if (!bubble) return;

    const { query: q, matchPositions: positions, activePos: active } = paramsRef.current;

    // First, strip any prior highlights so we always start from a clean DOM.
    unwrapHighlights(bubble);

    if (!q) return;

    const qLower = q.toLowerCase();
    const qlen = q.length;
    // Which occurrence index (0-based within this message) is the active one?
    const activeIdx = active >= 0 ? positions.indexOf(active) : -1;

    // Walk all text nodes under the bubble (skip <mark> nodes we may have
    // created, and script/style which shouldn't contain user text).
    const walker = document.createTreeWalker(bubble, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        const parent = node.parentElement;
        if (!parent) return NodeFilter.FILTER_REJECT;
        const tag = parent.tagName;
        // Skip our own highlight marks, plus non-rendered/script nodes.
        if (parent.classList.contains(HIT_CLASS) || tag === 'SCRIPT' || tag === 'STYLE') {
          return NodeFilter.FILTER_REJECT;
        }
        if (!node.nodeValue || node.nodeValue.length === 0) {
          return NodeFilter.FILTER_REJECT;
        }
        return NodeFilter.FILTER_ACCEPT;
      },
    });

    const textNodes: Text[] = [];
    let n: Node | null;
    while ((n = walker.nextNode())) textNodes.push(n as Text);

    let occurrence = 0; // running count of matches found across text nodes
    const activeMarkEls: HTMLElement[] = [];
    let madeAny = false;

    for (const textNode of textNodes) {
      const text = textNode.nodeValue!;
      const lower = text.toLowerCase();
      // Find every occurrence of the query within this text node.
      const ranges: { start: number; end: number }[] = [];
      let idx = 0;
      while ((idx = lower.indexOf(qLower, idx)) !== -1) {
        ranges.push({ start: idx, end: idx + qlen });
        idx += qlen;
      }
      if (ranges.length === 0) continue;

      madeAny = true;
      // Split this text node around the matches, wrapping each in a <mark>.
      // We process from the end so earlier offsets stay valid after splits.
      const parent = textNode.parentElement!;
      for (let i = ranges.length - 1; i >= 0; i--) {
        const { start, end } = ranges[i];
        const matchText = text.slice(start, end);
        const remainder = textNode.splitText(end);
        textNode.deleteData(start, qlen);
        const mark = document.createElement('mark');
        mark.className = HIT_CLASS;
        mark.textContent = matchText;
        parent.insertBefore(mark, remainder);
        // Track the occurrence index for this mark so we can find the active one.
        const thisOccurrence = occurrence + i;
        mark.dataset.occurrence = String(thisOccurrence);
        if (thisOccurrence === activeIdx) {
          mark.classList.add(ACTIVE_CLASS);
          activeMarkEls.push(mark);
        }
      }
      occurrence += ranges.length;
    }

    // Scroll the active match into view so the user actually sees it.
    if (activeMarkEls.length > 0) {
      const mark = activeMarkEls[0];
      mark.scrollIntoView({ block: 'center', behavior: 'smooth' });
    } else if (madeAny && positions.length > 0) {
      // No active match in this bubble but there are matches elsewhere; nothing
      // to scroll to here.
    }

    return () => {
      // Clean up highlights when the query closes or changes. We re-run the
      // effect on every query change anyway, but cleanup handles unmount too.
      unwrapHighlights(bubble);
    };
  }, [bubbleRef, content, query, activePos, matchPositions]);
}

// unwrapHighlights removes every <mark class="search-hit"> under root, replacing
// each with its text content merged back into adjacent text nodes. This
// restores React's expected text-node layout so subsequent re-renders don't
// fight stale wrapper elements.
function unwrapHighlights(root: HTMLElement) {
  const marks = root.querySelectorAll(`mark.${HIT_CLASS}`);
  marks.forEach((mark) => {
    const parent = mark.parentNode;
    if (!parent) return;
    // Merge the mark's text back into the surrounding text nodes where possible.
    while (mark.firstChild) {
      parent.insertBefore(mark.firstChild, mark);
    }
    parent.removeChild(mark);
    parent.normalize();
  });
}