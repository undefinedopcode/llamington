// Markdown: renders agent/user text as GitHub-flavoured markdown with syntax
// highlighting and a copy button on code blocks.

import { memo, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import rehypeHighlight from 'rehype-highlight';

function CodeBlock({ className, children }: { className?: string; children?: React.ReactNode }) {
  const [copied, setCopied] = useState(false);
  const lang = /language-(\w+)/.exec(className || '')?.[1] || 'text';

  const copy = () => {
    const text = String(children ?? '');
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="code-block">
      <div className="code-bar">
        <span className="code-lang">{lang}</span>
        <button className="code-copy" onClick={copy} title="Copy code">
          {copied ? '✓ copied' : 'copy'}
        </button>
      </div>
      <pre><code className={className}>{children}</code></pre>
    </div>
  );
}

export const Markdown = memo(function Markdown({ content }: { content: string }) {
  return (
    <div className="markdown">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        rehypePlugins={[[rehypeHighlight, { detect: true, ignoreMissing: true }]]}
        components={{
          // Wrap fenced code blocks with our toolbar. rehype-highlight adds
          // className "hljs language-xxx" to <code>; react-markdown passes
          // it through to the `code` component override.
          code({ node, className, children, ...props }) {
            // Inline code (no newline) vs block code.
            const isInline = !String(children).includes('\n') && !className;
            if (isInline) {
              return <code className="inline-code" {...props}>{children}</code>;
            }
            return <CodeBlock className={className}>{children}</CodeBlock>;
          },
          a({ node, ...props }) {
            return <a target="_blank" rel="noreferrer noopener" {...props} />;
          },
        }}
      >
        {content}
      </ReactMarkdown>
    </div>
  );
});