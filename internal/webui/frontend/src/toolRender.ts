// Tool rendering helpers — ports the TUI's render_tool.go logic to the web.
// Parses the JSON envelopes that wrap tool input/output so the UI can show
// terminal output for bash, diffs for edits, file previews for reads, etc.
// instead of dumping raw JSON.

// extractJSONField returns the string value of a top-level field in a JSON
// object, or "" when the input is not a JSON object, the field is absent, or
// its value is not a string. Mirrors extractJSONField in render_tool.go.
export function extractJSONField(jsonStr: string, field: string): string {
  if (!jsonStr) return '';
  try {
    const obj = JSON.parse(jsonStr);
    const v = obj?.[field];
    if (typeof v === 'string') return v;
    return '';
  } catch {
    return '';
  }
}

// extractJSONNumber returns an integer field as a decimal string, or "".
export function extractJSONNumber(jsonStr: string, field: string): string {
  if (!jsonStr) return '';
  try {
    const obj = JSON.parse(jsonStr);
    const v = obj?.[field];
    if (typeof v === 'number' && Number.isInteger(v)) return String(v);
    return '';
  } catch {
    return '';
  }
}

// extractJSONObject returns the full parsed object if the input is a JSON
// object, otherwise null. Used by bash output parsing.
export function tryParseObject(jsonStr: string): Record<string, unknown> | null {
  if (!jsonStr) return null;
  try {
    const v = JSON.parse(jsonStr);
    if (v && typeof v === 'object' && !Array.isArray(v)) return v as Record<string, unknown>;
    return null;
  } catch {
    return null;
  }
}

// extractMCPText unwraps a tool RawOutput back to its display text. The core
// handler wraps results as {"text":"..."}; MCP-style paths may wrap them as
// {"content":[{"type":"text","text":"..."}]} or [{"type":"text","text":"..."}].
// Returns the input unchanged when it is not JSON, or "" for JSON with no text.
export function extractMCPText(jsonStr: string): string {
  if (!jsonStr) return '';
  const trimmed = jsonStr.trimStart();
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return jsonStr;
  try {
    const v = JSON.parse(jsonStr);
    if (v && typeof v === 'object') {
      if (typeof v.text === 'string') return v.text;
      if (Array.isArray(v.content)) {
        for (const c of v.content) {
          if (c && typeof c.text === 'string') return c.text;
        }
      }
    }
    if (Array.isArray(v)) {
      for (const c of v) {
        if (c && typeof c.text === 'string') return c.text;
      }
    }
  } catch {
    // fall through
  }
  return '';
}

// shortPath returns a shortened file path (last 2 components).
export function shortPath(path: string): string {
  if (!path) return '';
  const parts = path.split('/');
  if (parts.length <= 2) return path;
  return '.../' + parts.slice(-2).join('/');
}

// ---- Line-level diff (LCS) ----

export type DiffOpKind = 'equal' | 'delete' | 'insert';
export interface DiffOp {
  kind: DiffOpKind;
  content: string;
}

// diffLines computes line-level diff ops between old and new via LCS.
// Ports diffLines in internal/llamington/diff.go.
export function diffLines(oldStr: string, newStr: string): DiffOp[] {
  const oldLines = oldStr ? oldStr.split('\n') : [];
  const newLines = newStr ? newStr.split('\n') : [];
  const n = oldLines.length;
  const m = newLines.length;

  // Build LCS table
  const lcs: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
  for (let i = 1; i <= n; i++) {
    for (let j = 1; j <= m; j++) {
      if (oldLines[i - 1] === newLines[j - 1]) {
        lcs[i][j] = lcs[i - 1][j - 1] + 1;
      } else if (lcs[i - 1][j] >= lcs[i][j - 1]) {
        lcs[i][j] = lcs[i - 1][j];
      } else {
        lcs[i][j] = lcs[i][j - 1];
      }
    }
  }

  // Backtrack
  const ops: DiffOp[] = [];
  let i = n, j = m;
  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && oldLines[i - 1] === newLines[j - 1]) {
      ops.push({ kind: 'equal', content: oldLines[i - 1] });
      i--; j--;
    } else if (j > 0 && (i === 0 || lcs[i][j - 1] >= lcs[i - 1][j])) {
      ops.push({ kind: 'insert', content: newLines[j - 1] });
      j--;
    } else {
      ops.push({ kind: 'delete', content: oldLines[i - 1] });
      i--;
    }
  }
  ops.reverse();
  return ops;
}

// ---- Language detection ----

const EXT_LANG: Record<string, string> = {
  go: 'go', ts: 'typescript', tsx: 'typescript', js: 'javascript', jsx: 'javascript',
  py: 'python', rb: 'ruby', rs: 'rust', java: 'java', kt: 'kotlin',
  sh: 'bash', bash: 'bash', zsh: 'bash', fish: 'bash',
  yml: 'yaml', yaml: 'yaml', json: 'json', toml: 'toml',
  md: 'markdown', markdown: 'markdown',
  html: 'xml', htm: 'xml', css: 'css', scss: 'scss',
  c: 'c', h: 'c', cpp: 'cpp', cc: 'cpp', hpp: 'cpp',
  sql: 'sql', xml: 'xml', dockerfile: 'dockerfile',
  swift: 'swift', php: 'php', lua: 'lua', r: 'r',
};

// langFromPath returns a highlight.js language name for a file path, or ''.
export function langFromPath(path: string): string {
  if (!path) return '';
  const base = path.split('/').pop() || '';
  const lower = base.toLowerCase();
  if (lower === 'dockerfile' || lower.startsWith('dockerfile.')) return 'dockerfile';
  if (lower === 'makefile' || lower.startsWith('makefile.')) return 'makefile';
  const ext = lower.includes('.') ? lower.split('.').pop() || '' : '';
  if (ext && EXT_LANG[ext]) return EXT_LANG[ext];
  // Files like ".bashrc" with no real ext but a known prefix.
  if (lower.startsWith('.bash')) return 'bash';
  return '';
}

// langFromShebang inspects the first line for a #! interpreter hint.
export function langFromShebang(text: string): string {
  const first = text.split('\n')[0] || '';
  if (!first.startsWith('#!')) return '';
  if (first.includes('python')) return 'python';
  if (first.includes('node')) return 'javascript';
  if (first.includes('ruby')) return 'ruby';
  if (first.includes('bash') || first.includes('sh') || first.includes('zsh')) return 'bash';
  return '';
}

// ---- Tool name helpers (mirror shortenToolName) ----

export function isBash(name: string): boolean { return name.toLowerCase().includes('bash'); }
export function isEdit(name: string): boolean { return name.toLowerCase().includes('edit'); }
export function isWrite(name: string): boolean {
  const n = name.toLowerCase();
  return n.includes('write') || n.includes('fs_write');
}
export function isRead(name: string): boolean {
  const n = name.toLowerCase();
  return n.includes('read') || n.includes('fs_read');
}
export function isReplaceLines(name: string): boolean { return name.toLowerCase().includes('replace_lines'); }
export function isInsert(name: string): boolean { return name.toLowerCase().includes('insert'); }
export function isSubagent(name: string): boolean { return name.toLowerCase().includes('subagent'); }

// ---- Collapsed-row summary ----

// A one-line summary of what a tool call did, shown inline on the collapsed
// tool header so you can follow a session without expanding every card:
// the command for Bash, the path for reads/edits, the pattern for greps, etc.
// `adds`/`dels` are set for edit-like tools so the header can show +N −M.
export interface ToolSummary { text: string; adds?: number; dels?: number; }

function firstLine(s: string): string {
  const i = s.indexOf('\n');
  return i >= 0 ? s.slice(0, i) : s;
}

// Count inserted/deleted lines between two strings via the shared diff.
function countDiff(oldStr: string, newStr: string): { adds: number; dels: number } {
  let adds = 0, dels = 0;
  for (const op of diffLines(oldStr, newStr)) {
    if (op.kind === 'insert') adds++;
    else if (op.kind === 'delete') dels++;
  }
  return { adds, dels };
}

export function toolSummary(tc: { title: string; rawInput: string; rawOutput: string }): ToolSummary {
  const name = tc.title;
  const filePath = () => extractJSONField(tc.rawInput, 'file_path') || extractJSONField(tc.rawInput, 'path');

  if (isBash(name)) return { text: firstLine(extractJSONField(tc.rawInput, 'command')) };

  if (isEdit(name)) {
    const { adds, dels } = countDiff(extractJSONField(tc.rawInput, 'old_string'), extractJSONField(tc.rawInput, 'new_string'));
    return { text: shortPath(filePath()), adds, dels };
  }
  if (isReplaceLines(name)) {
    const { adds, dels } = countDiff(extractJSONField(tc.rawOutput, 'old_content'), extractJSONField(tc.rawInput, 'new_content'));
    return { text: shortPath(filePath()), adds, dels };
  }
  if (isInsert(name)) {
    const { adds } = countDiff('', extractJSONField(tc.rawInput, 'content'));
    return { text: shortPath(filePath()), adds, dels: 0 };
  }
  if (isWrite(name)) {
    const { adds } = countDiff('', extractJSONField(tc.rawInput, 'content'));
    return { text: shortPath(filePath()), adds, dels: 0 };
  }
  if (isRead(name)) return { text: shortPath(filePath()) };

  const lower = name.toLowerCase();
  if (lower.includes('grep') || lower.includes('glob') || lower.includes('tree')) {
    return { text: extractJSONField(tc.rawInput, 'pattern') || extractJSONField(tc.rawInput, 'query') || extractJSONField(tc.rawInput, 'path') };
  }
  if (isSubagent(name)) return { text: firstLine(extractJSONField(tc.rawInput, 'prompt')) };

  return { text: '' };
}

// shortenToolName mirrors the TUI's shortenToolName so the web UI shows friendly
// tool names ("Subagent", "Bash", ...) instead of the raw tool identifier.
export function shortenToolName(title: string): string {
  const name = title.toLowerCase();
  switch (true) {
    case name.includes('bash'): return 'Bash';
    case name.includes('edit'): return 'Edit';
    case name.includes('write') || name.includes('fs_write'): return 'Write';
    case name.includes('read') || name.includes('fs_read'): return 'Read';
    case name.includes('glob'): return 'Glob';
    case name.includes('grep'): return 'Grep';
    case name.includes('replace_lines'): return 'ReplaceLines';
    case name.includes('insert'): return 'Insert';
    case name.includes('symbols'): return 'Symbols';
    case name.includes('recall'): return 'Recall';
    case name.startsWith('plan'): return 'Plan';
    case name.includes('web_fetch'): return 'WebFetch';
    case name.includes('web_search'): return 'WebSearch';
    case name.includes('ask_user_question'): return 'Question';
    case name.includes('tree'): return 'Tree';
    case name.includes('stat'): return 'Stat';
    case name.includes('diff'): return 'Diff';
    case name.includes('task_'): return 'Task';
    case name.includes('subagent'): return 'Subagent';
    default:
      if (name.includes('__')) return title.slice(title.lastIndexOf('__') + 2);
      return title;
  }
}