// Dialogs: permission approval + user-question modals.

import { memo, useState } from 'react';
import type { PermissionOption, UserQuestion } from '../types';
import { useFocusTrap } from '../useFocusTrap';

interface PermissionDialogProps {
  toolName: string;
  rawInput?: string;
  options: PermissionOption[];
  onRespond: (optionId: string) => void;
  onCancel?: () => void;
}

export const PermissionDialog = memo(function PermissionDialog({
  toolName, rawInput, options, onRespond, onCancel,
}: PermissionDialogProps) {
  const trapRef = useFocusTrap(true, onCancel);

  return (
    <div className="dialog-overlay">
      <div className="dialog" ref={trapRef} role="dialog" aria-modal="true" aria-label="Permission required">
        <h2>⚠ Permission required</h2>
        <p className="dialog-tool">
          <strong>{toolName}</strong> wants to run.
        </p>
        {rawInput && <pre className="dialog-pre">{rawInput}</pre>}
        <div className="dialog-actions">
          {options.map(opt => (
            <button
              key={opt.id}
              className={opt.id.startsWith('allow') ? 'primary' : ''}
              onClick={() => onRespond(opt.id)}
              title={opt.description}
            >
              {opt.label}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
});

interface QuestionDialogProps {
  questions: UserQuestion[];
  onRespond: (answers: Record<string, string>) => void;
  onCancel?: () => void;
}

export const QuestionDialog = memo(function QuestionDialog({
  questions, onRespond, onCancel,
}: QuestionDialogProps) {
  const [answers, setAnswers] = useState<Record<number, string>>({});
  const trapRef = useFocusTrap(true, onCancel);

  const pick = (qi: number, label: string) => {
    const next = { ...answers, [qi]: label };
    setAnswers(next);
    // If all answered, submit. Key the answers map by the question text (not a
    // positional q0/q1) so the bridge can format "- <question>: <answer>" and
    // the model receives the disambiguating question text — matching the TUI,
    // which keys Answers[q.Question] = label. The question text is used
    // verbatim as the key, matching what the bridge ranges over.
    if (questions.every((_, i) => next[i])) {
      const out: Record<string, string> = {};
      questions.forEach((q, i) => { out[q.question] = next[i]; });
      onRespond(out);
    }
  };

  return (
    <div className="dialog-overlay">
      <div className="dialog" ref={trapRef} role="dialog" aria-modal="true" aria-label="Question">
        {questions.map((q, qi) => (
          <div key={qi} className="q-block">
            <h3>{q.header}</h3>
            <p className="q-text">{q.question}</p>
            <div className="dialog-actions vertical">
              {q.options.map(opt => (
                <button
                  key={opt.label}
                  className={answers[qi] === opt.label ? 'primary' : ''}
                  onClick={() => pick(qi, opt.label)}
                >
                  <span className="q-opt-label">{opt.label}</span>
                  {opt.description && <span className="q-opt-desc">{opt.description}</span>}
                </button>
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
});