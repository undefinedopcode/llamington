// exportMarkdown: converts a list of ChatMessages into a well-formatted
// markdown string suitable for download or clipboard copy.

import type { ChatMessage } from './types';
import { shortenToolName } from './toolRender';

export function messagesToMarkdown(msgs: ChatMessage[], agentName = 'Llamington'): string {
  const lines: string[] = [];
  lines.push(`# ${agentName} Conversation`);
  lines.push('');
  lines.push(`_Exported ${new Date().toLocaleString()}_`);
  lines.push('');

  for (const m of msgs) {
    switch (m.role) {
      case 'user':
        lines.push('---');
        lines.push('');
        lines.push('### You');
        lines.push('');
        lines.push(m.content);
        lines.push('');
        if (m.images && m.images.length > 0) {
          lines.push(`_(${m.images.length} image attachment(s))_`);
          lines.push('');
        }
        break;

      case 'assistant':
        lines.push('### ' + agentName);
        lines.push('');
        lines.push(m.content);
        lines.push('');
        break;

      case 'tool':
        if (m.toolCall) {
          const tc = m.toolCall;
          const verb = shortenToolName(tc.title);
          lines.push(`<details>`);
          lines.push(`<summary><code>${verb}</code> — ${tc.status}</summary>`);
          lines.push('');
          if (tc.rawInput) {
            lines.push('**Input:**');
            lines.push('');
            lines.push('```json');
            lines.push(tryFormatJSON(tc.rawInput));
            lines.push('```');
            lines.push('');
          }
          if (tc.rawOutput) {
            lines.push('**Output:**');
            lines.push('');
            lines.push('```');
            const outText = tryFormatJSON(tc.rawOutput);
            lines.push(outText.length > 4000 ? outText.slice(0, 4000) + '\n… (truncated)' : outText);
            lines.push('```');
            lines.push('');
          }
          lines.push('</details>');
          lines.push('');
        }
        break;

      case 'system':
      case 'command':
        lines.push('> ' + m.content.replace(/\n/g, '\n> '));
        lines.push('');
        break;
    }
  }

  return lines.join('\n');
}

function tryFormatJSON(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}
