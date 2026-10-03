// RemoteApp: the phone's screen for Llamington Remote.
//
// One machine, several terminals: the header carries a switcher with one
// chip per session, and each session keeps its own transcript, composer and
// sheet in a SessionView that stays mounted while hidden, so switching back
// shows what was there without a replay. The transcript reducer, markdown
// renderer and dialog components are the web UI's own; what is new here is
// the envelope protocol (useRemote) and the mobile layout.

import { useCallback, useEffect, useRef, useState } from 'react';
import { Message } from '../components/Message';
import { PermissionDialog, QuestionDialog } from '../components/Dialogs';
import { WorkflowsPanel } from '../components/WorkflowsPanel';
import { useMessages, nextId } from '../useMessages';
import type { RequestPermissionRequest, AskUserQuestionRequest } from '../types';
import { adoptPairingToken, adoptSessionFromHash, remote, setToken, useRemote, type SessionState } from './useRemote';
import {
  currentPushState, currentSubscription, disablePush, enablePush,
  onInstallAvailable, promptInstall, type PushState,
} from './push';
import './remote.css';

function fmtElapsed(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  const m = Math.floor(s / 60);
  return `${m}:${String(s % 60).padStart(2, '0')}`;
}

const PUSH_LABEL: Record<PushState, string> = {
  unsupported: 'No notifications here',
  'needs-install': 'Install to get notified',
  blocked: 'Notifications blocked',
  off: 'Notify me',
  on: 'Notifying',
};

const STATUS_LABEL: Record<string, string> = {
  pairing: 'Not paired',
  connecting: 'Connecting',
  replaying: 'Catching up',
  live: 'Live',
  offline: 'Reconnecting',
};

export default function RemoteApp() {
  // Adopt a token from the pairing link before the connection hook runs.
  const [paired, setPaired] = useState<boolean>(() => !!adoptPairingToken());
  const { status, sessions, activeId, host, vapidPublicKey } = useRemote();
  const [toast, setToast] = useState<string | null>(null);
  const [push, setPush] = useState<PushState>('off');
  const [canInstall, setCanInstall] = useState(false);
  const [now, setNow] = useState(Date.now());
  const [wfOpen, setWfOpen] = useState(false);

  const active = sessions.find(s => s.id === activeId) ?? null;
  const live = status === 'live';

  // The workflow panel asks for its data through the web UI's call shape;
  // here the list comes from the session state the hub keeps current and
  // the detail from a round trip to that terminal. A ref keeps the panel's
  // own refresh timer reading the newest list without re-creating it.
  const activeRef = useRef(active);
  activeRef.current = active;
  const wfCall = useCallback(async (method: string, params?: unknown) => {
    const s = activeRef.current;
    if (!s) return { error: { message: 'no session' } };
    if (method === 'workflow_list') return { result: { instances: s.workflows ?? [] } };
    if (method === 'workflow_status') {
      try {
        const instance = await remote.workflowStatus(s.id, (params as { id: string }).id);
        return { result: { instance } };
      } catch (e) {
        return { error: { message: (e as Error).message } };
      }
    }
    return { error: { message: `unknown call ${method}` } };
  }, []);
  const wfCancel = useCallback(async (id: string) => {
    const s = activeRef.current;
    if (!s) return;
    try { await remote.workflowCancel(s.id, id); setToast('Workflow cancelled'); }
    catch (e) { setToast((e as Error).message); }
  }, []);
  const wfRunning = active?.workflows?.filter(w => w.status === 'running' || w.status === 'paused').length ?? 0;
  const wfCount = active?.workflows?.length ?? 0;

  useEffect(() => {
    const offErr = remote.onError(setToast);
    const offPush = remote.onPushOk((subscribed, _count, sent) => {
      if (sent !== undefined) setToast(sent > 0 ? 'Test notification sent' : 'No phone is subscribed');
      else setToast(subscribed ? 'Notifications on' : 'Notifications off');
      setPush(subscribed ? 'on' : 'off');
    });
    return () => { offErr(); offPush(); };
  }, []);

  // Notification state, the install prompt, and messages from the worker:
  // a push that arrived while the app was on screen, or a tapped
  // notification naming the session to show.
  useEffect(() => {
    currentPushState().then(setPush);
    const offInstall = onInstallAvailable(setCanInstall);
    const onMessage = (e: MessageEvent) => {
      const d = e.data as { type?: string; url?: string; data?: { title?: string; body?: string; session?: string } } | undefined;
      if (d?.type === 'push' && d.data?.title) {
        setToast(d.data.body ? `${d.data.title}: ${d.data.body}` : d.data.title);
        if (d.data.session) remote.setActive(d.data.session);
      } else if (d?.type === 'open' && d.url) {
        const i = d.url.indexOf('#');
        if (i >= 0) adoptSessionFromHash(d.url.slice(i));
      }
    };
    navigator.serviceWorker?.addEventListener('message', onMessage);
    return () => { offInstall(); navigator.serviceWorker?.removeEventListener('message', onMessage); };
  }, []);

  // Each time the connection goes live, remind the hub of this phone's
  // subscription: a rotated token forgets them, and this makes the repair
  // automatic.
  useEffect(() => {
    if (status !== 'live') return;
    currentSubscription().then(sub => { if (sub) remote.pushSubscribe(sub.toJSON()); });
  }, [status]);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(null), 3500);
    return () => clearTimeout(t);
  }, [toast]);

  // Elapsed clock while the active session's turn runs.
  const turnActive = active?.turn.active ?? false;
  useEffect(() => {
    if (!turnActive) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [turnActive]);

  const togglePush = useCallback(async () => {
    try {
      if (push === 'on') {
        const endpoint = await disablePush();
        if (endpoint) remote.pushUnsubscribe(endpoint);
        setPush('off');
      } else if (push === 'off') {
        const sub = await enablePush(vapidPublicKey);
        remote.pushSubscribe(sub);
      } else if (push === 'needs-install') {
        setToast('Add this page to your Home Screen first (Share → Add to Home Screen), then open it from there.');
      } else if (push === 'blocked') {
        setToast('Notifications are blocked for this site in the browser settings.');
      }
    } catch (e) {
      setToast((e as Error).message);
    }
  }, [push, vapidPublicKey]);

  if (!paired || status === 'pairing') {
    return <PairScreen onPaired={() => { setPaired(true); remote.reconnect(); }} toast={toast} />;
  }

  const startedAt = active?.turn.startedAt ? new Date(active.turn.startedAt).getTime() : now;

  return (
    <div className={`remote status-${status}`}>
      <header className="remote-head">
        <div className="remote-title">
          <span className="remote-model">{active?.model || 'Llamington'}</span>
          <span className="remote-sep">·</span>
          <span className="remote-cwd" title={active?.cwd}>{active?.name ?? ''}</span>
          {active?.branch && <span className="remote-branch">{active.branch}</span>}
        </div>
        <div className="remote-state">
          {turnActive ? (
            <>
              <span className="remote-dot running" aria-hidden />
              <span>Turn running · {fmtElapsed(now - startedAt)}</span>
              <button className="remote-cancel" onClick={() => remote.cancel()}>Cancel</button>
            </>
          ) : (
            <>
              <span className={`remote-dot ${live ? 'live' : 'off'}`} aria-hidden />
              <span>
                {STATUS_LABEL[status] ?? status}
                {active?.turn.stopReason ? ` · last turn: ${active.turn.stopReason}` : ''}
              </span>
              {host && <span className="remote-host">{host}</span>}
            </>
          )}
        </div>
        {sessions.length > 1 && (
          <div className="remote-switcher" role="tablist" aria-label="Sessions">
            {sessions.map(s => (
              <button
                key={s.id}
                role="tab"
                aria-selected={s.id === activeId}
                className={`remote-chip${s.id === activeId ? ' active' : ''}`}
                onClick={() => remote.setActive(s.id)}
                title={s.cwd}
              >
                {s.turn.active && <span className="remote-dot running" aria-hidden />}
                {s.name || s.id}
                {s.pending && <span className="remote-badge" aria-label="needs an answer">!</span>}
              </button>
            ))}
          </div>
        )}
        <div className="remote-tools">
          <button
            className={`remote-bell ${push}`}
            onClick={togglePush}
            disabled={push === 'unsupported' || !live}
            aria-pressed={push === 'on'}
            title={push === 'on' ? 'Tap to turn notifications off' : 'Get a notification when the agent needs you'}
          >
            <span aria-hidden>{push === 'on' ? '🔔' : '🔕'}</span> {PUSH_LABEL[push]}
          </button>
          {push === 'on' && (
            <button className="remote-link" onClick={() => remote.pushTest()} disabled={!live}>Test</button>
          )}
          {canInstall && (
            <button className="remote-link" onClick={() => promptInstall()}>Install app</button>
          )}
          {wfCount > 0 && (
            <button className={`remote-wf${wfRunning > 0 ? ' busy' : ''}`} onClick={() => setWfOpen(true)} title="Workflows in this session">
              <span aria-hidden>⚙</span> {wfRunning > 0 ? `${wfRunning} running` : `${wfCount} workflow${wfCount === 1 ? '' : 's'}`}
            </button>
          )}
        </div>
        {active?.plan && (
          <div className="remote-plan">
            <span className="remote-plan-title">{active.plan.title}</span>
            <span className="remote-plan-count">
              {active.plan.steps.filter(s => s.status === 'completed').length}/{active.plan.steps.length}
            </span>
          </div>
        )}
      </header>

      {sessions.length === 0 && (
        <div className="remote-empty">
          {live ? 'No llamington session is running on this machine right now.' : 'Connecting to the machine…'}
        </div>
      )}
      {sessions.map(s => (
        <SessionView key={s.id} session={s} active={s.id === activeId} live={live} onToast={setToast} />
      ))}

      {toast && <div className="remote-toast" role="status">{toast}</div>}

      {wfOpen && active && (
        <WorkflowsPanel wsCall={wfCall} onClose={() => setWfOpen(false)} onCancel={wfCancel} />
      )}
    </div>
  );
}

// SessionView is one terminal's transcript, composer and sheet. It stays
// mounted while hidden so its transcript survives switching.
function SessionView({ session, active, live, onToast }: {
  session: SessionState; active: boolean; live: boolean; onToast: (t: string) => void;
}) {
  const { messages, setMessages, handleUpdate, toggleTool } = useMessages();
  const [input, setInput] = useState('');
  const [permission, setPermission] = useState<{ id: number | string | null; req: RequestPermissionRequest } | null>(null);
  const [question, setQuestion] = useState<{ id: number | string | null; req: AskUserQuestionRequest } | null>(null);
  const chatRef = useRef<HTMLDivElement>(null);
  const id = session.id;

  useEffect(() => {
    const offUpdate = remote.onUpdate((sid, u) => { if (sid === id) handleUpdate(u); });
    // Prompts from either keyboard appear here; the phone's own are not
    // added locally, they come back as a user frame like everything else.
    const offUser = remote.onUser((sid, text) => {
      if (sid !== id) return;
      setMessages(prev => [...prev, { id: nextId(), role: 'user', content: text, timestamp: Date.now() }]);
    });
    const offReq = remote.onRequest((sid, method, params, rid) => {
      if (sid !== id) return;
      if (method === 'session/request_permission') setPermission({ id: rid, req: params as RequestPermissionRequest });
      else if (method === 'session/ask_user_question') setQuestion({ id: rid, req: params as AskUserQuestionRequest });
    });
    const offClosed = remote.onRequestClosed((sid, _rid, by) => {
      if (sid !== id) return;
      setPermission(null);
      setQuestion(null);
      if (by === 'tui') onToast(`Answered in the terminal (${session.name})`);
    });
    return () => { offUpdate(); offUser(); offReq(); offClosed(); };
  }, [id, handleUpdate, setMessages, onToast, session.name]);

  // Follow the stream.
  useEffect(() => {
    const el = chatRef.current;
    if (!el || !active) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 160;
    if (nearBottom) el.scrollTop = el.scrollHeight;
  }, [messages, active]);

  const turnActive = session.turn.active;
  const sendPrompt = useCallback(() => {
    const text = input.trim();
    if (!text || turnActive || !live) return;
    remote.prompt(text, id);
    setInput('');
  }, [input, turnActive, live, id]);

  return (
    <div className="remote-view" hidden={!active}>
      <div className="chat remote-chat" ref={chatRef} aria-live={active ? 'polite' : 'off'}>
        {messages.length === 0 && (
          <div className="remote-empty">
            {live ? 'Nothing yet in this session. What happens in the terminal shows up here.' : 'Connecting to the session…'}
          </div>
        )}
        {messages.map((msg, i) => (
          <Message key={msg.id} msg={msg} prevRole={messages[i - 1]?.role} onToggle={toggleTool} />
        ))}
      </div>

      <div className="remote-composer">
        <textarea
          id={`remote-input-${id}`}
          value={input}
          onChange={e => setInput(e.target.value)}
          placeholder={turnActive ? 'A turn is running' : live ? `Message ${session.name || 'Llamington'}` : 'Reconnecting…'}
          disabled={turnActive || !live}
          rows={1}
          enterKeyHint="send"
        />
        <button className="remote-send" onClick={sendPrompt} disabled={!input.trim() || turnActive || !live}>Send</button>
      </div>

      {active && permission && (
        <PermissionDialog
          toolName={permission.req.toolCall.title || permission.req.toolCall.name}
          rawInput={permission.req.toolCall.rawInput}
          options={permission.req.options}
          onRespond={(optionId) => {
            remote.respond(permission.id, { outcome: { type: 'selected', optionId } }, id);
            setPermission(null);
          }}
          onCancel={() => {
            remote.respond(permission.id, { outcome: { type: 'cancelled' } }, id);
            setPermission(null);
          }}
        />
      )}
      {active && question && (
        <QuestionDialog
          questions={question.req.questions}
          onRespond={(answers) => {
            remote.respond(question.id, { answers }, id);
            setQuestion(null);
          }}
          onCancel={() => {
            remote.respond(question.id, { cancelled: true }, id);
            setQuestion(null);
          }}
        />
      )}
    </div>
  );
}

function PairScreen({ onPaired, toast }: { onPaired: () => void; toast: string | null }) {
  const [value, setValue] = useState('');
  return (
    <div className="remote remote-pair">
      <div className="remote-pair-card">
        <h1>Llamington Remote</h1>
        <p>In the terminal, type <code>/remote</code> and scan the code with this phone. Or paste the pairing link here.</p>
        <input
          id="remote-pair-input"
          value={value}
          onChange={e => setValue(e.target.value)}
          placeholder="https://…/remote#pair=…"
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
        />
        <button className="remote-send" disabled={!value.trim()} onClick={() => { setToken(value); onPaired(); }}>Pair</button>
        {toast && <p className="remote-pair-note">{toast}</p>}
      </div>
    </div>
  );
}
