// ToolDetails: renders the expanded body of a tool call with rich formatting
// — bash as a terminal block, edits/writes as a highlighted diff, reads as a
// code preview — instead of dumping raw JSON. Ports the TUI's
// renderToolDetails (internal/llamington/render_tool.go) to the web.

import { memo, useMemo } from 'react';
import hljs from 'highlight.js';
import type { ToolCallState } from '../types';
import {
  extractJSONField, extractJSONNumber, extractMCPText, tryParseObject,
  shortPath, diffLines, langFromPath, langFromShebang,
  isBash, isEdit, isWrite, isRead, isReplaceLines, isInsert,
} from '../toolRender';

// Highlight a single line of code in a language. Returns HTML string.
function highlightLine(code: string, lang: string): string {
  if (!lang || !code.trim()) return escapeHtml(code);
  try {
    const res = hljs.highlight(code, { language: lang, ignoreIllegals: true });
    return res.value;
  } catch {
    return escapeHtml(code);
  }
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

// ---- Bash terminal view ----

const BashView = memo(function BashView({ tc }: { tc: ToolCallState }) {
  const cmd = extractJSONField(tc.rawInput, 'command');
  const cwd = extractJSONField(tc.rawInput, 'cwd');
  const obj = tryParseObject(tc.rawOutput);
  const exitCode = obj && typeof obj.exitCode === 'number' ? obj.exitCode
    : (extractJSONNumber(tc.rawOutput, 'exitCode') ? Number(extractJSONNumber(tc.rawOutput, 'exitCode')) : null);
  const stdout = obj && typeof obj.stdout === 'string' ? obj.stdout : extractJSONField(tc.rawOutput, 'stdout');
  const stderr = obj && typeof obj.stderr === 'string' ? obj.stderr : extractJSONField(tc.rawOutput, 'stderr');

  // Fallback: output may be plain text (not structured) — unwrap MCP envelope.
  let plainOut = '';
  if (stdout === '' && stderr === '') {
    plainOut = extractMCPText(tc.rawOutput);
  }

  const failed = exitCode !== null && exitCode !== 0;

  return (
    <div className="term-block">
      <div className="term-prompt">
        <span className="term-prompt-mark">$</span>
        <span className="term-cmd">{cmd || '(no command)'}</span>
      </div>
      {cwd && <div className="term-cwd">{cwd}</div>}
      <div className="term-output">
        {stdout && <pre className="term-stdout">{stdout}</pre>}
        {stderr && <pre className="term-stderr">{stderr}</pre>}
        {!stdout && !stderr && plainOut && <pre className="term-stdout">{plainOut}</pre>}
      </div>
      {exitCode !== null && (
        <div className={`term-exit ${failed ? 'term-exit-fail' : 'term-exit-ok'}`}>
          {failed ? `exit ${exitCode}` : 'exit 0'}
        </div>
      )}
    </div>
  );
});

// ---- Diff view (edit / write / insert / replace_lines) ----

const DiffView = memo(function DiffView({
  tc, oldStr, newStr, filePath, startLine,
}: { tc: ToolCallState; oldStr: string; newStr: string; filePath: string; startLine: number }) {
  const ops = useMemo(() => diffLines(oldStr, newStr), [oldStr, newStr]);
  const lang = useMemo(() => {
    const fromPath = langFromPath(filePath);
    if (fromPath) return fromPath;
    const fromShebang = langFromShebang(newStr || oldStr);
    if (fromShebang) return fromShebang;
    return '';
  }, [filePath, newStr, oldStr]);

  let lineNo = startLine > 0 ? startLine : 1;

  return (
    <div className="diff-block">
      {filePath && <div className="diff-filepath">{filePath}</div>}
      <div className="diff-lines">
        {ops.map((op, i) => {
          const hl = highlightLine(op.content, lang);
          const lineEl = (
            <code className="hljs" dangerouslySetInnerHTML={{ __html: hl || '&nbsp;' }} />
          );
          if (op.kind === 'equal') {
            const n = lineNo++;
            return (
              <div key={i} className="diff-line diff-equal">
                <span className="diff-gutter">{n}</span>
                <span className="diff-sign"> </span>
                {lineEl}
              </div>
            );
          }
          if (op.kind === 'insert') {
            return (
              <div key={i} className="diff-line diff-add">
                <span className="diff-gutter">+</span>
                <span className="diff-sign">+</span>
                {lineEl}
              </div>
            );
          }
          return (
            <div key={i} className="diff-line diff-del">
              <span className="diff-gutter">-</span>
              <span className="diff-sign">-</span>
              {lineEl}
            </div>
          );
        })}
      </div>
    </div>
  );
});

// ---- Code preview (read) ----

const CodePreview = memo(function CodePreview({ tc }: { tc: ToolCallState }) {
  const content = useMemo(() => extractMCPText(tc.rawOutput) || tc.rawOutput, [tc.rawOutput]);
  const filePath = extractJSONField(tc.rawInput, 'file_path') || extractJSONField(tc.rawInput, 'path');
  const lang = langFromPath(filePath) || langFromShebang(content) || '';
  const lines = useMemo(() => content.split('\n'), [content]);
  const MAX = 50;
  const shown = lines.length > MAX ? [...lines.slice(0, MAX), `… (${lines.length - MAX} more lines)`] : lines;

  return (
    <div className="diff-block">
      {filePath && <div className="diff-filepath">{filePath}</div>}
      <div className="diff-lines">
        {shown.map((line, i) => {
          if (line.startsWith('…')) {
            return <div key={i} className="diff-line diff-equal diff-more"><span className="diff-gutter"> </span><span className="diff-sign"> </span><code>{line}</code></div>;
          }
          const hl = highlightLine(line, lang);
          return (
            <div key={i} className="diff-line diff-equal">
              <span className="diff-gutter">{i + 1}</span>
              <span className="diff-sign"> </span>
              <code className="hljs" dangerouslySetInnerHTML={{ __html: hl || '&nbsp;' }} />
            </div>
          );
        })}
      </div>
    </div>
  );
});

// ---- File list (grep / glob / tree) ----

const FileListView = memo(function FileListView({ tc }: { tc: ToolCallState }) {
  const content = useMemo(() => extractMCPText(tc.rawOutput) || tc.rawOutput, [tc.rawOutput]);
  const lines = useMemo(() => content.split('\n').filter(l => l.trim() !== ''), [content]);
  const MAX = 40;
  const shown = lines.length > MAX ? [...lines.slice(0, MAX), `… (${lines.length - MAX} more)`] : lines;
  return (
    <div className="file-list">
      {shown.map((line, i) => (
        <div key={i} className="file-list-row">{line.startsWith('…') ? line : shortPath(line)}</div>
      ))}
    </div>
  );
});

// ---- Fallback plain text ----

const PlainView = memo(function PlainView({ tc }: { tc: ToolCallState }) {
  const text = useMemo(() => extractMCPText(tc.rawOutput) || tc.rawOutput, [tc.rawOutput]);
  if (!text) return null;
  return <pre className="tool-pre">{text}</pre>;
});

// ---- Dispatch ----

export const ToolDetails = memo(function ToolDetails({ tc }: { tc: ToolCallState }) {
  const name = tc.title;

  // Bash → terminal view.
  if (isBash(name)) {
    return <BashView tc={tc} />;
  }

  // Edit → diff of old_string vs new_string.
  if (isEdit(name)) {
    const filePath = extractJSONField(tc.rawInput, 'file_path');
    const oldStr = extractJSONField(tc.rawInput, 'old_string');
    const newStr = extractJSONField(tc.rawInput, 'new_string');
    const outText = extractMCPText(tc.rawOutput);
    const startLine = extractStartLine(outText);
    if (oldStr || newStr) {
      return <DiffView tc={tc} oldStr={oldStr} newStr={newStr} filePath={filePath} startLine={startLine} />;
    }
    return <PlainView tc={tc} />;
  }

  // replace_lines → diff old_content (from rawOutput) vs new_content.
  if (isReplaceLines(name)) {
    const filePath = extractJSONField(tc.rawInput, 'file_path');
    const newStr = extractJSONField(tc.rawInput, 'new_content');
    const oldStr = extractJSONField(tc.rawOutput, 'old_content');
    const s = extractJSONNumber(tc.rawInput, 'start_line');
    const startLine = s ? Number(s) : 0;
    if (oldStr || newStr) {
      return <DiffView tc={tc} oldStr={oldStr} newStr={newStr} filePath={filePath} startLine={startLine} />;
    }
    return <PlainView tc={tc} />;
  }

  // Insert → diff (empty old vs new content).
  if (isInsert(name)) {
    const filePath = extractJSONField(tc.rawInput, 'file_path');
    const newStr = extractJSONField(tc.rawInput, 'content');
    const s = extractJSONNumber(tc.rawInput, 'line');
    const startLine = s ? Number(s) : 0;
    if (newStr) {
      return <DiffView tc={tc} oldStr="" newStr={newStr} filePath={filePath} startLine={startLine} />;
    }
    return <PlainView tc={tc} />;
  }

  // Write → show full new content as a code preview.
  if (isWrite(name)) {
    const filePath = extractJSONField(tc.rawInput, 'file_path');
    const content = extractJSONField(tc.rawInput, 'content');
    if (content) {
      return <DiffView tc={tc} oldStr="" newStr={content} filePath={filePath} startLine={1} />;
    }
    return <PlainView tc={tc} />;
  }

  // Read → code preview.
  if (isRead(name)) {
    return <CodePreview tc={tc} />;
  }

  // grep / glob / tree → file list.
  const lower = name.toLowerCase();
  if (lower.includes('grep') || lower.includes('glob') || lower.includes('tree')) {
    return <FileListView tc={tc} />;
  }

  return <PlainView tc={tc} />;
});

// extractStartLine pulls "(lines N-M)" from edit tool output. Returns N or 0.
function extractStartLine(output: string): number {
  const m = /\(lines (\d+)-\d+\)/.exec(output);
  if (m && m[1]) {
    const n = parseInt(m[1], 10);
    if (!Number.isNaN(n)) return n;
  }
  return 0;
}