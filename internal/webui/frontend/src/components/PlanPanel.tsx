// PlanPanel: a collapsible panel that slides out from the right showing the
// agent's active plan state. Driven by plan_update session updates emitted
// from the bridge after each planner tool call.

import { memo } from 'react';
import type { PlanState, PlanStep, PlanStepStatus } from '../types';

const STATUS_ICON: Record<PlanStepStatus, string> = {
  completed: '✓',
  in_progress: '→',
  pending: '○',
  skipped: '–',
};

function stepClass(status: PlanStepStatus): string {
  switch (status) {
    case 'completed': return 'plan-step done';
    case 'in_progress': return 'plan-step active';
    case 'skipped': return 'plan-step skipped';
    default: return 'plan-step';
  }
}

function progress(plan: PlanState): { done: number; total: number; frac: number } {
  const total = plan.steps.length;
  const done = plan.steps.filter(s => s.status === 'completed' || s.status === 'skipped').length;
  return { done, total, frac: total ? done / total : 0 };
}

export const PlanPanel = memo(function PlanPanel({
  plan,
  collapsed,
  onToggle,
}: {
  plan: PlanState;
  collapsed: boolean;
  onToggle: () => void;
}) {
  const { done, total, frac } = progress(plan);
  const allDone = total > 0 && done === total;

  return (
    <aside className={`plan-panel${collapsed ? ' collapsed' : ''}`} aria-label="Plan">
      <button className="plan-tab" onClick={onToggle} title={collapsed ? 'Show plan' : 'Hide plan'} aria-expanded={!collapsed}>
        <span className="plan-tab-icon">📋</span>
        {!collapsed && <span className="plan-tab-label">Plan</span>}
        <span className="plan-tab-count">{done}/{total}</span>
      </button>

      <div className="plan-panel-body">
        <header className="plan-head">
          <h3 className="plan-title" title={plan.title}>{plan.title}</h3>
          <button className="plan-close" onClick={onToggle} title="Collapse" aria-label="Collapse plan">›</button>
        </header>

        <div className="plan-progress" aria-label={`${done} of ${total} steps done`}>
          <div className="plan-progress-bar" style={{ width: `${frac * 100}%` }} />
        </div>
        <div className="plan-progress-text">
          {allDone ? <span className="plan-complete">All steps complete ✓</span> : `${done}/${total} steps done`}
        </div>

        <ol className="plan-steps">
          {plan.steps.map((step: PlanStep) => (
            <li key={step.id} className={stepClass(step.status)}>
              <span className="plan-step-icon" aria-hidden>{STATUS_ICON[step.status]}</span>
              <div className="plan-step-content">
                <div className="plan-step-title">{step.title}</div>
                {step.description && <div className="plan-step-desc">{step.description}</div>}
              </div>
            </li>
          ))}
        </ol>
      </div>
    </aside>
  );
});