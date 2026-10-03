// RemoteApp: the phone's single screen for Llamington Remote.
//
// Header with the session and turn state, the transcript, a composer, and a
// bottom sheet whenever the agent is waiting on a decision. The transcript
// reducer, markdown renderer and dialog components are the web UI's own; what
// is new here is the envelope protocol (useRemote) and the mobile layout.

import { useCallback, useEffect, useRef, useState } from 'react';
import { Message } from '../components/Message';
import { PermissionDialog, QuestionDialog } from '../components/Dialogs';
import { useMessages, nextId } from '../useMessages';
import type { RequestPermissionRequest, AskUserQuestionRequest } from '../types';
import { adoptPairingToken, remote, setToken, useRemote } from './useRemote';
import {
  currentPushState, currentSubscription, disablePush, enablePush,
  onInstallAvailable, promptInstall, type PushState,
} from './push';
import './remote.css';

function basename(p: string): string {
  const parts = p.replace(/\/+$/, '').split('/');
  return parts[parts.length - 1] || p;
}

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
  const { status, snapshot, turn } = useRemote();
  const { messages, setMessages, handleUpdate, toggleTool, plan } = useMessages();
  const [input, setInput] = useState('');
  const [toast, setToast] = useState<string | null>(null);
  const [permission, setPermission] = useState<{ id: number | string | null; req: RequestPermissionRequest } | null>(null);
  const [question, setQuestion] = useState<{ id: number | string | null; req: AskUserQuestionRequest } | null>(null);
  const [now, setNow] = useState(Date.now());
  const [push, setPush] = useState<PushState>('off');
  const [canInstall, setCanInstall] = useState(false);
  const chatRef = useRef<HTMLDivElement>(null);

  // Transcript, requests and envelope events.
  useEffect(() => {
    const offUpdate = remote.onUpdate(handleUpdate);
    // Prompts from either keyboard appear here; the phone's own are not
    // added locally, they come back as a user frame like everything else.
    const offUser = remote.onUser((text) => {
      setMessages(prev => [...prev, { id: nextId(), role: 'user', content: text, timestamp: Date.now() }]);
    });
    const offReq = remote.onRequest((method, params, id) => {
      if (method === 'session/request_permission') {
        setPermission({ id, req: params as RequestPermissionRequest });
      } else if (method === 'session/ask_user_question') {
        setQuestion({ id, req: params as AskUserQuestionRequest });
      }
    });
    const offClosed = remote.onRequestClosed((_id, by) => {
      setPermission(null);
      setQuestion(null);
      if (by === 'tui') setToast('Answered in the terminal');
    });
    const offErr = remote.onError(setToast);
    const offPush = remote.onPushOk((subscribed, _count, sent) => {
      if (sent !== undefined) setToast(sent > 0 ? 'Test notification sent' : 'No phone is subscribed');
      else setToast(subscribed ? 'Notifications on' : 'Notifications off');
      setPush(subscribed ? 'on' : 'off');
    });
    return () => { offUpdate(); offUser(); offReq(); offClosed(); offErr(); offPush(); };
  }, [handleUpdate, setMessages]);

  // Notification state, the install prompt, and pushes that arrive while
  // the app is on screen (the worker hands those to the page instead).
  useEffect(() => {
    currentPushState().then(setPush);
    const offInstall = onInstallAvailable(setCanInstall);
    const onMessage = (e: MessageEvent) => {
      const d = e.data as { type?: string; data?: { title?: string; body?: string } } | undefined;
      if (d?.type === 'push' && d.data?.title) setToast(d.data.body ? `${d.data.title}: ${d.data.body}` : d.data.title);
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

  const togglePush = useCallback(async () => {
    try {
      if (push === 'on') {
        const endpoint = await disablePush();
        if (endpoint) remote.pushUnsubscribe(endpoint);
        setPush('off');
      } else if (push === 'off') {
        const sub = await enablePush(snapshot?.vapidPublicKey ?? '');
        remote.pushSubscribe(sub);
      } else if (push === 'needs-install') {
        setToast('Add this page to your Home Screen first (Share → Add to Home Screen), then open it from there.');
      } else if (push === 'blocked') {
        setToast('Notifications are blocked for this site in the browser settings.');
      }
    } catch (e) {
      setToast((e as Error).message);
    }
  }, [push, snapshot?.vapidPublicKey]);

  // A reconnect replays from the last seen frame, so the transcript keeps
  // growing; nothing to clear.

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(null), 3500);
    return () => clearTimeout(t);
  }, [toast]);

  // Elapsed clock while a turn runs.
  useEffect(() => {
    if (!turn.active) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [turn.active]);

  // Follow the stream.
  useEffect(() => {
    const el = chatRef.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 160;
    if (nearBottom) el.scrollTop = el.scrollHeight;
  }, [messages]);

  const sendPrompt = useCallback(() => {
    const text = input.trim();
    if (!text || turn.active || status !== 'live') return;
    remote.prompt(text);
    setInput('');
  }, [input, turn.active, status]);

  if (!paired || status === 'pairing') {
    return <PairScreen onPaired={() => { setPaired(true); remote.reconnect(); }} toast={toast} />;
  }

  const startedAt = turn.startedAt ? new Date(turn.startedAt).getTime() : now;
  const planDone = plan ? plan.steps.filter(s => s.status === 'completed').length : 0;
  const live = status === 'live';

  return (
    <div className={`remote status-${status}`}>
      <header className="remote-head">
        <div className="remote-title">
          <span className="remote-model">{snapshot?.model || 'Llamington'}</span>
          <span className="remote-sep">·</span>
          <span className="remote-cwd" title={snapshot?.cwd}>{snapshot ? basename(snapshot.cwd) : ''}</span>
          {snapshot?.branch && <span className="remote-branch">{snapshot.branch}</span>}
        </div>
        <div className="remote-state">
          {turn.active ? (
            <>
              <span className="remote-dot running" aria-hidden />
              <span>Turn running · {fmtElapsed(now - startedAt)}</span>
              <button className="remote-cancel" onClick={() => remote.cancel()}>Cancel</button>
            </>
          ) : (
            <>
              <span className={`remote-dot ${live ? 'live' : 'off'}`} aria-hidden />
              <span>{STATUS_LABEL[status] ?? status}{!turn.active && turn.stopReason ? ` · last turn: ${turn.stopReason}` : ''}</span>
              {snapshot?.host && <span className="remote-host">{snapshot.host}</span>}
            </>
          )}
        </div>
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
        </div>
        {plan && (
          <div className="remote-plan">
            <span className="remote-plan-title">{plan.title}</span>
            <span className="remote-plan-count">{planDone}/{plan.steps.length}</span>
          </div>
        )}
      </header>

      <div className="chat remote-chat" ref={chatRef} aria-live="polite">
        {messages.length === 0 && (
          <div className="remote-empty">
            {status === 'live' ? 'Nothing yet this session. What happens in the terminal shows up here.' : 'Connecting to the session…'}
          </div>
        )}
        {messages.map((msg, i) => (
          <Message key={msg.id} msg={msg} prevRole={messages[i - 1]?.role} onToggle={toggleTool} />
        ))}
      </div>

      <div className="remote-composer">
        <textarea
          id="remote-input"
          value={input}
          onChange={e => setInput(e.target.value)}
          placeholder={turn.active ? 'A turn is running' : live ? 'Message Llamington' : 'Reconnecting…'}
          disabled={turn.active || !live}
          rows={1}
          enterKeyHint="send"
        />
        <button className="remote-send" onClick={sendPrompt} disabled={!input.trim() || turn.active || !live}>Send</button>
      </div>

      {toast && <div className="remote-toast" role="status">{toast}</div>}

      {permission && (
        <PermissionDialog
          toolName={permission.req.toolCall.title || permission.req.toolCall.name}
          rawInput={permission.req.toolCall.rawInput}
          options={permission.req.options}
          onRespond={(optionId) => {
            remote.respond(permission.id, { outcome: { type: 'selected', optionId } });
            setPermission(null);
          }}
          onCancel={() => {
            remote.respond(permission.id, { outcome: { type: 'cancelled' } });
            setPermission(null);
          }}
        />
      )}
      {question && (
        <QuestionDialog
          questions={question.req.questions}
          onRespond={(answers) => {
            remote.respond(question.id, { answers });
            setQuestion(null);
          }}
          onCancel={() => {
            remote.respond(question.id, { cancelled: true });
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
