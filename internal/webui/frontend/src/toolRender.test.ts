// Unit tests for toolRender.ts — pure functions for tool rendering, diffing,
// language detection, and JSON extraction.

import { describe, it, expect } from 'vitest';
import {
  extractJSONField, extractJSONNumber, extractMCPText, tryParseObject,
  shortPath, diffLines, langFromPath, langFromShebang,
  isBash, isEdit, isWrite, isRead, isReplaceLines, isInsert, isSubagent,
  shortenToolName, toolSummary,
} from './toolRender';

// ---- extractJSONField ----

describe('extractJSONField', () => {
  it('returns empty string for empty input', () => {
    expect(extractJSONField('', 'key')).toBe('');
  });

  it('extracts a string field from a JSON object', () => {
    expect(extractJSONField('{"file_path":"/src/main.go"}', 'file_path')).toBe('/src/main.go');
  });

  it('returns empty string for non-string field values', () => {
    expect(extractJSONField('{"count":42}', 'count')).toBe('');
  });

  it('returns empty string for missing field', () => {
    expect(extractJSONField('{"a":1}', 'b')).toBe('');
  });

  it('returns empty string for invalid JSON', () => {
    expect(extractJSONField('not json', 'key')).toBe('');
  });

  it('handles nested objects (returns empty for non-string)', () => {
    expect(extractJSONField('{"nested":{"inner":"val"}}', 'nested')).toBe('');
  });
});

// ---- extractJSONNumber ----

describe('extractJSONNumber', () => {
  it('returns empty string for empty input', () => {
    expect(extractJSONNumber('', 'key')).toBe('');
  });

  it('extracts an integer field as a decimal string', () => {
    expect(extractJSONNumber('{"exitCode":0}', 'exitCode')).toBe('0');
  });

  it('returns empty string for non-integer numbers', () => {
    expect(extractJSONNumber('{"pi":3.14}', 'pi')).toBe('');
  });

  it('returns empty string for string values', () => {
    expect(extractJSONNumber('{"code":"0"}', 'code')).toBe('');
  });
});

// ---- extractMCPText ----

describe('extractMCPText', () => {
  it('returns empty string for empty input', () => {
    expect(extractMCPText('')).toBe('');
  });

  it('returns plain text unchanged', () => {
    expect(extractMCPText('hello world')).toBe('hello world');
  });

  it('unwraps {"text":"..."} envelope', () => {
    expect(extractMCPText('{"text":"hello"}')).toBe('hello');
  });

  it('unwraps {"content":[{"type":"text","text":"..."}]} envelope', () => {
    expect(extractMCPText('{"content":[{"type":"text","text":"result"}]}')).toBe('result');
  });

  it('unwraps array envelope [{"type":"text","text":"..."}]', () => {
    expect(extractMCPText('[{"type":"text","text":"array result"}]')).toBe('array result');
  });

  it('returns empty string for JSON with no text', () => {
    expect(extractMCPText('{"error":"something"}')).toBe('');
  });

  it('returns empty string for empty JSON object', () => {
    expect(extractMCPText('{}')).toBe('');
  });
});

// ---- tryParseObject ----

describe('tryParseObject', () => {
  it('returns null for empty input', () => {
    expect(tryParseObject('')).toBeNull();
  });

  it('parses a valid JSON object', () => {
    expect(tryParseObject('{"a":1}')).toEqual({ a: 1 });
  });

  it('returns null for JSON arrays', () => {
    expect(tryParseObject('[1,2,3]')).toBeNull();
  });

  it('returns null for invalid JSON', () => {
    expect(tryParseObject('not json')).toBeNull();
  });
});

// ---- shortPath ----

describe('shortPath', () => {
  it('returns empty string for empty input', () => {
    expect(shortPath('')).toBe('');
  });

  it('returns path unchanged if <= 2 components', () => {
    expect(shortPath('src/main.go')).toBe('src/main.go');
  });

  it('shortens to last 2 components', () => {
    expect(shortPath('a/b/c/d/file.go')).toBe('.../d/file.go');
  });
});

// ---- diffLines ----

describe('diffLines', () => {
  it('returns all equal for identical strings', () => {
    const ops = diffLines('a\nb\nc', 'a\nb\nc');
    expect(ops).toEqual([
      { kind: 'equal', content: 'a' },
      { kind: 'equal', content: 'b' },
      { kind: 'equal', content: 'c' },
    ]);
  });

  it('detects insertions', () => {
    const ops = diffLines('a\nc', 'a\nb\nc');
    expect(ops).toEqual([
      { kind: 'equal', content: 'a' },
      { kind: 'insert', content: 'b' },
      { kind: 'equal', content: 'c' },
    ]);
  });

  it('detects deletions', () => {
    const ops = diffLines('a\nb\nc', 'a\nc');
    expect(ops).toEqual([
      { kind: 'equal', content: 'a' },
      { kind: 'delete', content: 'b' },
      { kind: 'equal', content: 'c' },
    ]);
  });

  it('handles completely different strings', () => {
    const ops = diffLines('old', 'new');
    expect(ops).toEqual([
      { kind: 'delete', content: 'old' },
      { kind: 'insert', content: 'new' },
    ]);
  });

  it('handles empty old string', () => {
    const ops = diffLines('', 'a\nb');
    expect(ops).toEqual([
      { kind: 'insert', content: 'a' },
      { kind: 'insert', content: 'b' },
    ]);
  });

  it('handles empty new string', () => {
    const ops = diffLines('a\nb', '');
    expect(ops).toEqual([
      { kind: 'delete', content: 'a' },
      { kind: 'delete', content: 'b' },
    ]);
  });

  it('handles both empty', () => {
    expect(diffLines('', '')).toEqual([]);
  });

  it('handles multiline with mixed changes', () => {
    const ops = diffLines('line1\nline2\nline3', 'line1\nline2b\nline3\nline4');
    expect(ops).toEqual([
      { kind: 'equal', content: 'line1' },
      { kind: 'delete', content: 'line2' },
      { kind: 'insert', content: 'line2b' },
      { kind: 'equal', content: 'line3' },
      { kind: 'insert', content: 'line4' },
    ]);
  });
});

// ---- langFromPath ----

describe('langFromPath', () => {
  it('returns empty string for empty path', () => {
    expect(langFromPath('')).toBe('');
  });

  it('detects Go files', () => {
    expect(langFromPath('main.go')).toBe('go');
  });

  it('detects TypeScript files', () => {
    expect(langFromPath('App.tsx')).toBe('typescript');
    expect(langFromPath('utils.ts')).toBe('typescript');
  });

  it('detects Python files', () => {
    expect(langFromPath('script.py')).toBe('python');
  });

  it('detects Dockerfile', () => {
    expect(langFromPath('Dockerfile')).toBe('dockerfile');
    expect(langFromPath('Dockerfile.prod')).toBe('dockerfile');
  });

  it('detects Makefile', () => {
    expect(langFromPath('Makefile')).toBe('makefile');
  });

  it('detects hidden bash files', () => {
    expect(langFromPath('.bashrc')).toBe('bash');
  });

  it('returns empty for unknown extensions', () => {
    expect(langFromPath('data.bin')).toBe('');
  });
});

// ---- langFromShebang ----

describe('langFromShebang', () => {
  it('returns empty for non-shebang text', () => {
    expect(langFromShebang('print("hello")')).toBe('');
  });

  it('detects python shebang', () => {
    expect(langFromShebang('#!/usr/bin/env python3\nprint("hi")')).toBe('python');
  });

  it('detects node shebang', () => {
    expect(langFromShebang('#!/usr/bin/node\nconsole.log("hi")')).toBe('javascript');
  });

  it('detects bash shebang', () => {
    expect(langFromShebang('#!/bin/bash\necho hi')).toBe('bash');
  });

  it('detects ruby shebang', () => {
    expect(langFromShebang('#!/usr/bin/ruby\nputs "hi"')).toBe('ruby');
  });
});

// ---- Tool name helpers ----

describe('tool name helpers', () => {
  it('isBash detects bash tools', () => {
    expect(isBash('bash')).toBe(true);
    expect(isBash('mcp__bash')).toBe(true);
    expect(isBash('edit')).toBe(false);
  });

  it('isEdit detects edit tools', () => {
    expect(isEdit('edit')).toBe(true);
    expect(isEdit('str_replace_editor')).toBe(true);
    expect(isEdit('bash')).toBe(false);
  });

  it('isWrite detects write tools', () => {
    expect(isWrite('write')).toBe(true);
    expect(isWrite('fs_write')).toBe(true);
    expect(isWrite('read')).toBe(false);
  });

  it('isRead detects read tools', () => {
    expect(isRead('read')).toBe(true);
    expect(isRead('fs_read')).toBe(true);
    expect(isRead('write')).toBe(false);
  });

  it('isReplaceLines detects replace_lines tools', () => {
    expect(isReplaceLines('replace_lines')).toBe(true);
    expect(isReplaceLines('edit')).toBe(false);
  });

  it('isInsert detects insert tools', () => {
    expect(isInsert('insert')).toBe(true);
    expect(isInsert('edit')).toBe(false);
  });

  it('isSubagent detects subagent tools', () => {
    expect(isSubagent('subagent')).toBe(true);
    expect(isSubagent('mcp__subagent')).toBe(true);
    expect(isSubagent('bash')).toBe(false);
  });
});

// ---- shortenToolName ----

describe('shortenToolName', () => {
  it('returns Bash for bash tools', () => {
    expect(shortenToolName('bash')).toBe('Bash');
    expect(shortenToolName('mcp__bash')).toBe('Bash');
  });

  it('returns Edit for edit tools', () => {
    expect(shortenToolName('edit')).toBe('Edit');
  });

  it('returns Write for write tools', () => {
    expect(shortenToolName('write')).toBe('Write');
    expect(shortenToolName('fs_write')).toBe('Write');
  });

  it('returns Read for read tools', () => {
    expect(shortenToolName('read')).toBe('Read');
    expect(shortenToolName('fs_read')).toBe('Read');
  });

  it('returns Grep for grep tools', () => {
    expect(shortenToolName('grep')).toBe('Grep');
  });

  it('returns Glob for glob tools', () => {
    expect(shortenToolName('glob')).toBe('Glob');
  });

  it('returns Subagent for subagent tools', () => {
    expect(shortenToolName('subagent')).toBe('Subagent');
  });

  it('returns WebFetch for web_fetch tools', () => {
    expect(shortenToolName('web_fetch')).toBe('WebFetch');
  });

  it('returns WebSearch for web_search tools', () => {
    expect(shortenToolName('web_search')).toBe('WebSearch');
  });

  it('returns Question for ask_user_question', () => {
    expect(shortenToolName('ask_user_question')).toBe('Question');
  });

  it('strips mcp__ prefix for unknown tools', () => {
    expect(shortenToolName('mcp__custom_tool')).toBe('custom_tool');
  });

  it('returns original title for unknown tools without prefix', () => {
    expect(shortenToolName('unknown_tool')).toBe('unknown_tool');
  });
});

// ---- toolSummary ----

describe('toolSummary', () => {
  it('returns command for bash tools', () => {
    const tc = { title: 'bash', rawInput: '{"command":"ls -la"}', rawOutput: '{}' };
    expect(toolSummary(tc).text).toBe('ls -la');
  });

  it('returns short path for read tools', () => {
    const tc = { title: 'read', rawInput: '{"file_path":"/home/user/project/src/main.go"}', rawOutput: '{}' };
    expect(toolSummary(tc).text).toBe('.../src/main.go');
  });

  it('returns short path and diff stats for edit tools', () => {
    const tc = {
      title: 'edit',
      rawInput: '{"file_path":"/a/b/file.ts","old_string":"hello","new_string":"hello world"}',
      rawOutput: '{}',
    };
    const s = toolSummary(tc);
    expect(s.text).toBe('.../b/file.ts');
    expect(s.adds).toBe(1);
    expect(s.dels).toBe(1);
  });

  it('returns pattern for grep tools', () => {
    const tc = { title: 'grep', rawInput: '{"pattern":"TODO"}', rawOutput: '{}' };
    expect(toolSummary(tc).text).toBe('TODO');
  });

  it('returns prompt first line for subagent tools', () => {
    const tc = { title: 'subagent', rawInput: '{"prompt":"Find all bugs\\nand fix them"}', rawOutput: '{}' };
    expect(toolSummary(tc).text).toBe('Find all bugs');
  });

  it('returns empty text for unknown tools', () => {
    const tc = { title: 'unknown', rawInput: '{}', rawOutput: '{}' };
    expect(toolSummary(tc).text).toBe('');
  });
});
