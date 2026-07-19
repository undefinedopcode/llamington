// Dialogs: permission approval + user-question modals.

import { memo, useState } from 'react';
import type { PermissionOption, UserQuestion } from '../types';

interface PermissionDialogProps {
  toolName: string;
  rawInput?: string;
  options: PermissionOption[];
  onRespond: (optionId: string) => void;
}

export const PermissionDialog = memo(function PermissionDialog({
  toolName, rawInput, options, onRespond,
}: PermissionDialogProps) {
  return (
    <div className="dialog-overlay">
      <div className="dialog">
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
}

export const QuestionDialog = memo(function QuestionDialog({
  questions, onRespond,
}: QuestionDialogProps) {
  const [answers, setAnswers] = useState<Record<number, string>>({});

  const pick = (qi: number, label: string) => {
    const next = { ...answers, [qi]: label };
    setAnswers(next);
    // If all answered, submit.
    if (questions.every((_, i) => next[i])) {
      const out: Record<string, string> = {};
      questions.forEach((_, i) => { out[`q${i}`] = next[i]; });
      onRespond(out);
    }
  };

  return (
    <div className="dialog-overlay">
      <div className="dialog">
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