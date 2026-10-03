// WorkflowsPanel: a modal overlay mirroring the TUI's /workflows dialog. The
// list view shows running + recent workflow instances (running first, then by
// recency); selecting one drills into a detail view of its step history, with
// the selected step's captured output and any error expanded inline. A refresh
// button re-queries the store. The data is fetched directly from the shared
// workflow store via the server-side intercept (workflow_list / workflow_status),
// independent of any active session/prompt.

import { memo, useCallback, useEffect, useRef, useState } from 'react';
import type {
  WorkflowInstance, WorkflowListResult, WorkflowStatusResult, WorkflowSummary,
} from '../types';
import { useFocusTrap } from '../useFocusTrap';

interface Props {
  wsCall: (method: string, params?: unknown) => Promise<{ result?: unknown; error?: { message: string } | null }>;
  onClose: () => void;
  // onCancel, when given, offers a cancel control on a running or paused
  // instance's detail view (the phone offers it; the web UI does not yet).
  onCancel?: (id: string) => Promise<void> | void;
}

// statusIcon maps a workflow status to a single-glyph icon, matching the TUI's
// workflowStatusIcon so the two UIs read the same at a glance.
function statusIcon(status: WorkflowSummary['status']): string {
  switch (status) {
    case 'running':   return '●';
    case 'succeeded': return '✓';
    case 'failed':    return '✗';
    case 'cancelled': return '⊘';
    case 'paused':    return '⏸';
    default:          return '?';
  }
}

// shortID trims a wf_… instance id to its first 10 chars for compact display.
function shortID(id: string): string {
  return id.length > 10 ? id.slice(0, 10) + '…' : id;
}

function formatAge(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  const sec = Math.max(0, Math.floor((Date.now() - d.getTime()) / 1000));
  if (sec < 60) return `${sec}s ago`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ago`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ago`;
  const day = Math.floor(hr / 24);
  return `${day}d ago`;
}

function formatDuration(startedIso: string, endedIso: string): string {
  const s = new Date(startedIso).getTime();
  const e = new Date(endedIso).getTime();
  if (isNaN(s) || isNaN(e)) return '';
  const ms = Math.max(0, e - s);
  if (ms < 1000) return `${ms}ms`;
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  return `${min}m${rem}s`;
}

export const WorkflowsPanel = memo(function WorkflowsPanel({ wsCall, onClose, onCancel }: Props) {
  const trapRef = useFocusTrap(true, onClose);
  // Two taps to cancel: the first arms, the second confirms.
  const [cancelArmed, setCancelArmed] = useState(false);
  const [summaries, setSummaries] = useState<WorkflowSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | undefined>(undefined);
  const [selected, setSelected] = useState(0);
  // Detail view: a fetched instance snapshot + the selected step row whose raw
  // captured output is expanded inline. detailId === null means list view.
  const [detailId, setDetailId] = useState<string | null>(null);
  const [detail, setDetail] = useState<WorkflowInstance | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState<string | undefined>(undefined);
  const [selectedRow, setSelectedRow] = useState(0);
  const refreshTimer = useRef<ReturnType<typeof setInterval> | null>(null);

  // sortRunningFirst sorts summaries with running instances first, then by
  // most-recently-updated. Stable so equal-status keeps recency order.
  const sortRunningFirst = useCallback((s: WorkflowSummary[]): WorkflowSummary[] => {
    return [...s].sort((a, b) => {
      const ar = a.status === 'running' ? 1 : 0;
      const br = b.status === 'running' ? 1 : 0;
      if (ar !== br) return br - ar; // running before non-running
      return new Date(b.updatedAt).getTime() - new Date(a.updatedAt).getTime();
    });
  }, []);

  const refreshList = useCallback(async () => {
    const resp = await wsCall('workflow_list', {});
    if (resp.error) {
      setError(resp.error.message);
      setLoading(false);
      return;
    }
    const list = (resp.result as WorkflowListResult | null)?.instances ?? [];
    setSummaries(sortRunningFirst(list));
    setLoading(false);
  }, [wsCall, sortRunningFirst]);

  // Initial load.
  useEffect(() => {
    refreshList();
  }, [refreshList]);

  // Auto-refresh the list while the panel is open so running instances update
  // without the user pressing Refresh. 5s matches the TUI's ambient cadence.
  useEffect(() => {
    refreshTimer.current = setInterval(() => {
      // Only refresh the list view; the detail view refreshes on its own loop.
      if (detailId === null) refreshList();
    }, 5000);
    return () => {
      if (refreshTimer.current) clearInterval(refreshTimer.current);
    };
  }, [refreshList, detailId]);

  // Fetch the detail snapshot when a row is opened, and poll it while open so
  // running instances update live (mirrors refreshWorkflowDialog in the TUI).
  const openDetail = useCallback(async (id: string) => {
    setDetailId(id);
    setDetail(null);
    setDetailError(undefined);
    setDetailLoading(true);
    const resp = await wsCall('workflow_status', { id });
    setDetailLoading(false);
    if (resp.error) {
      setDetailError(resp.error.message);
      return;
    }
    const inst = (resp.result as WorkflowStatusResult | null)?.instance ?? null;
    setDetail(inst);
    if (inst && inst.history.length > 0) {
      setSelectedRow(inst.history.length - 1); // start at the latest step
    } else {
      setSelectedRow(0);
    }
  }, [wsCall]);

  useEffect(() => {
    if (detailId === null) return;
    const timer = setInterval(() => {
      wsCall('workflow_status', { id: detailId }).then(resp => {
        if (resp.error) return;
        const inst = (resp.result as WorkflowStatusResult | null)?.instance ?? null;
        if (!inst) return;
        setDetail(prev => {
          // Keep the selected row in range as history grows.
          if (selectedRow >= inst.history.length) {
            setSelectedRow(Math.max(0, inst.history.length - 1));
          }
          return inst;
        });
      });
    }, 3000);
    return () => clearInterval(timer);
  }, [detailId, wsCall, selectedRow]);

  // Keyboard handling: Escape closes (detail → list first, then the panel).
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      if (detailId !== null) {
        setDetailId(null);
        setDetail(null);
        setDetailError(undefined);
      } else {
        onClose();
      }
    }
  };

  const renderList = () => (
    <>
      <div className="workflows-header">
        <h2>Workflows</h2>
        <div className="workflows-header-actions">
          <button className="workflow-btn" onClick={refreshList} title="Refresh list">↻ Refresh</button>
          <button className="dialog-close" onClick={onClose} title="Close (Escape)" aria-label="Close">×</button>
        </div>
      </div>

      <div className="workflows-list">
        {loading && <div className="workflows-empty">Loading…</div>}
        {!loading && error && <div className="workflows-empty workflows-error">{error}</div>}
        {!loading && !error && summaries.length === 0 && (
          <div className="workflows-empty">No workflow instances.</div>
        )}
        {!loading && !error && summaries.map((s, i) => (
          <div
            key={s.id}
            className={`workflow-row${i === selected ? ' selected' : ''}`}
            onClick={() => setSelected(i)}
            onDoubleClick={() => openDetail(s.id)}
            title="Click to select, double-click for details"
          >
            <span className={`workflow-icon status-${s.status}`} title={s.status}>{statusIcon(s.status)}</span>
            <span className="workflow-def">{s.definition}</span>
            <span className="workflow-id">{shortID(s.id)}</span>
            <span className={`workflow-status status-${s.status}`}>{s.status}</span>
            <span className="workflow-state">{s.currentState}</span>
            <span className="workflow-age">{formatAge(s.updatedAt)}</span>
            <button
              className="workflow-btn primary"
              onClick={(e) => { e.stopPropagation(); openDetail(s.id); }}
              title="View details"
            >Details</button>
          </div>
        ))}
      </div>
      <div className="workflows-footer">
        <span className="workflows-hint">Double-click or Details to drill in · Esc to close</span>
      </div>
    </>
  );

  const renderDetail = () => {
    if (detailLoading && !detail) {
      return <div className="workflows-empty">Loading…</div>;
    }
    if (detailError && !detail) {
      return <div className="workflows-empty workflows-error">{detailError}</div>;
    }
    if (!detail) {
      return <div className="workflows-empty">Instance not found.</div>;
    }
    return (
      <>
        <div className="workflows-header">
          <h2>{detail.definition} · {shortID(detail.id)}</h2>
          <div className="workflows-header-actions">
            <button className="workflow-btn" onClick={() => { setDetailId(null); setDetail(null); }} title="Back to list">← Back</button>
            <button className="dialog-close" onClick={onClose} title="Close (Escape)" aria-label="Close">×</button>
          </div>
        </div>

        <div className="workflow-detail-status">
          <span className={`workflow-icon status-${detail.status}`} title={detail.status}>{statusIcon(detail.status)}</span>
          <span className={`workflow-status status-${detail.status}`}>{detail.status}</span>
          <span className="workflow-state">state: {detail.currentState}</span>
          {onCancel && (detail.status === 'running' || detail.status === 'paused') && (
            <button
              className={`workflow-btn workflow-cancel${cancelArmed ? ' armed' : ''}`}
              onClick={async () => {
                if (!cancelArmed) { setCancelArmed(true); return; }
                setCancelArmed(false);
                await onCancel(detail.id);
                const resp = await wsCall('workflow_status', { id: detail.id });
                const inst = (resp.result as WorkflowStatusResult | null)?.instance ?? null;
                if (inst) setDetail(inst);
              }}
              onBlur={() => setCancelArmed(false)}
            >
              {cancelArmed ? 'Tap again to cancel' : 'Cancel workflow'}
            </button>
          )}
        </div>

        {detail.error && (
          <div className="workflows-error-line">Error: {detail.error}</div>
        )}

        <div className="workflows-steps">
          {detail.history.length === 0 && (
            <div className="workflows-empty">(no steps yet)</div>
          )}
          {detail.history.map((step, i) => {
            const arrow = step.nextState ? `${step.state} → ${step.nextState}` : step.state;
            const expanded = i === selectedRow;
            return (
              <div
                key={i}
                className={`workflow-step${expanded ? ' selected' : ''}`}
                onClick={() => setSelectedRow(i)}
              >
                <div className="workflow-step-head">
                  <span className="workflow-step-idx">{i + 1}.</span>
                  <span className="workflow-step-arrow">{arrow}</span>
                  <span className="workflow-step-dur">{formatDuration(step.started, step.ended)}</span>
                  {step.error && <span className="workflow-step-err" title={step.error}>[error]</span>}
                </div>
                {expanded && step.captured && (
                  <div className="workflow-step-output">output: {step.captured}</div>
                )}
                {expanded && step.error && (
                  <div className="workflow-step-output workflows-error">{step.error}</div>
                )}
              </div>
            );
          })}
        </div>

        {Object.keys(detail.context).length > 0 && (
          <div className="workflow-context">
            <span className="workflow-context-label">Context:</span>
            {Object.entries(detail.context).map(([k, v]) => (
              <span className="workflow-context-key" key={k} title={String(v)}>{k}={String(v).slice(0, 30)}</span>
            ))}
          </div>
        )}
        <div className="workflows-footer">
          <span className="workflows-hint">Click a step to expand · ← Back returns to the list · Esc to close</span>
        </div>
      </>
    );
  };

  return (
    <div className="dialog-overlay" onClick={onClose}>
      <div
        className="dialog workflows-panel"
        ref={trapRef}
        role="dialog"
        aria-modal="true"
        aria-label="Workflows"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
      >
        {detailId !== null ? renderDetail() : renderList()}
      </div>
    </div>
  );
});