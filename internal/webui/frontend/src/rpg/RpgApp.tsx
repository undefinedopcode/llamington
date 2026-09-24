// RPG mode shell. Owns the canvas mount, the DOM composer, the scroll modal
// and the session plumbing; the Game instance renders everything else.

import { useCallback, useEffect, useRef, useState } from 'react';
import { useWebSocket } from '../useWebSocket';
import { useMessages, nextId } from '../useMessages';
import { Markdown } from '../components/Markdown';
import { ToolDetails } from '../components/ToolDetails';
import { loadCache, saveCache, contextToChatMessages, toContextMessages } from '../sessionCache';
import { Update } from '../types';
import type {
  ChatMessage, SessionSummary, ContextMessage, RequestPermissionRequest, ToolCallState,
  AskUserQuestionRequest, ArtifactListResult, WorkflowListResult, MemoryListResult,
} from '../types';
import { Game, manaLeft } from './engine/game';
import { installTrueTypeAtlas } from './engine/font';
import fontUrl from './assets/MinecraftStandard.otf?url';
import { TOWN, MAPS } from './town';
import {
  toPlain, castGlyph, apprentices, apprenticeNpcs, planView, houseSessions, lastExchange,
  bookTurns, shelfSessions, searchSessions, sessionLabel, errandFor, litHouses,
  memoryLabel, memoryText, apprenticeBook, wardenDetail, workFx, toolLabel, forgedItems,
} from './bind';
import './rpg.css';

const HELP = [
  'ARROWS or WASD to walk. Z, SPACE or ENTER to talk and to turn pages. ESC steps away from a conversation, even while Llamington is still working; talk to him again to listen.',
  'Hold Z to hurry the words along; T cycles the text speed. X opens the quest log. L unrolls the scroll of a long reply while it is on screen, or the whole transcript otherwise. M cycles the sound: music and effects, effects only, or none.',
  'Llamington waits in the square. The guild hall keeps the apprentice roster, the library keeps every past tale and the manuscripts, the inn offers fresh rooms and a menu of spells, the smith at the forge keeps every file Llamington has reforged, the board posts quests, the shrine by the pond holds what Llamington remembers, and the houses on the south road are the most recent tales.',
].join('\n\n');

type Scroll =
  | { kind: 'reply'; title: string; md: string }
  | { kind: 'transcript' }
  | { kind: 'inspect'; title: string; tc: ToolCallState }
  | null;

export default function RpgApp() {
  const ws = useWebSocket();
  const {
    messages, setMessages, commands, agentName, model, contextTokens, maxTokens, plan,
    streamingIdRef, handleUpdate,
  } = useMessages();

  const hostRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const gameRef = useRef<Game | null>(null);
  const taRef = useRef<HTMLTextAreaElement>(null);

  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [activeSessionId, setActiveSessionId] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [composer, setComposer] = useState<null | 'prompt' | 'search'>(null);
  const [input, setInput] = useState('');
  const [scroll, setScroll] = useState<Scroll>(null);
  const [srText, setSrText] = useState('');

  // Latest values for the stable game event handlers.
  const latest = useRef({ messages, sessions, pending, agentName, model, contextTokens, maxTokens, commands });
  latest.current = { messages, sessions, pending, agentName, model, contextTokens, maxTokens, commands };
  const loadedForSessionRef = useRef<string | null>(null);
  // The Game is built once; its callbacks go through refs so they always see
  // the current handlers (and the current ws.sessionId) rather than the
  // first render's.
  const talkRef = useRef<(id: string) => void>(() => {});
  const useRef_ = useRef<(id: string) => void>(() => {});
  // Raw markdown of the reply currently streaming into the dialogue box.
  const rawRef = useRef('');
  const streamActiveRef = useRef(false);
  // Resolvers waiting for the scroll modal to close (the warden's Inspect).
  const scrollWaitersRef = useRef<(() => void)[]>([]);
  const readScroll = useCallback((s: NonNullable<Scroll>) => new Promise<void>(resolve => {
    scrollWaitersRef.current.push(resolve);
    setScroll(s);
  }), []);
  // Tool calls seen this turn: the first non-empty input (updates may omit
  // it) for the rising label, and which have already been announced.
  const toolInputsRef = useRef(new Map<string, string>());
  const toolsDoneRef = useRef(new Set<string>());
  // The raw reply as the scroll when the dialogue box cannot do it justice.
  const scrollOf = (md: string): string | null => (toPlain(md).hasScroll ? md : null);

  // ---- session plumbing (mirrors App.tsx) ----

  const refreshSessions = useCallback(async () => {
    if (!ws.sessionId) return;
    const resp = await ws.call('session/list', { sessionId: ws.sessionId });
    if (resp.error) return;
    setSessions((resp.result as { sessions?: SessionSummary[] }).sessions ?? []);
  }, [ws]);

  useEffect(() => {
    if (activeSessionId) saveCache(activeSessionId, messages);
  }, [messages, activeSessionId]);

  useEffect(() => {
    if (!ws.sessionId) return;
    if (loadedForSessionRef.current !== ws.sessionId) {
      loadedForSessionRef.current = ws.sessionId;
      setActiveSessionId(ws.sessionId);
      setMessages(loadCache(ws.sessionId));
    }
    refreshSessions();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ws.sessionId]);

  const selectSession = useCallback(async (s: SessionSummary) => {
    const game = gameRef.current;
    setActiveSessionId(s.id);
    streamingIdRef.current = null;
    setMessages(loadCache(s.id));
    const resp = await ws.call('session/load', { sessionId: s.id });
    if (resp.error) { game?.say('HOUSE', `The door is stuck. ${resp.error.message}`); return; }
    const ctx = (resp.result as { messages?: ContextMessage[] }).messages ?? [];
    const chat = contextToChatMessages(ctx);
    setMessages(chat);
    saveCache(s.id, chat);
    if (ws.sessionId && chat.length > 0) {
      ws.call('session/load_context', { sessionId: ws.sessionId, messages: toContextMessages(chat) }).catch(() => {});
    }
    game?.showBanner(new Date(s.startTime).toLocaleDateString().toUpperCase());
    const ex = lastExchange(chat);
    if (ex) {
      const p = toPlain(ex.assistant);
      game?.say('LLAMINGTON', `Ah, you're back. Last time you asked: "${ex.user.slice(0, 80)}"\n\n${p.text}`, scrollOf(ex.assistant));
    } else {
      game?.say('LLAMINGTON', 'You settle in. Nothing much happened here yet.');
    }
  }, [ws, streamingIdRef, setMessages]);

  // Read a stored transcript in the book without touching the live session.
  const readSession = useCallback(async (s: SessionSummary) => {
    const game = gameRef.current;
    const resp = await ws.call('session/load', { sessionId: s.id });
    if (resp.error) { game?.say('KEEPER', `That volume is missing. ${resp.error.message}`); return; }
    const ctx = (resp.result as { messages?: ContextMessage[] }).messages ?? [];
    const turns = bookTurns(contextToChatMessages(ctx), latest.current.agentName);
    if (!turns.length) { game?.say('KEEPER', 'The pages are blank.'); return; }
    game?.openBook(turns);
  }, [ws]);

  // Offer one session from a shelf: read it here, or carry it to the square.
  const offerSession = useCallback(async (s: SessionSummary) => {
    const game = gameRef.current;
    if (!game) return;
    const when = new Date(s.startTime).toLocaleString();
    const i = await game.choose('KEEPER', `${when}: "${s.preview.slice(0, 60)}"`, [
      { label: 'Read it here', description: 'Turn the pages at a desk.' },
      { label: 'Take it to the square', description: 'Llamington will continue this tale.' },
      { label: 'Put it back' },
    ]);
    if (i === 0) readSession(s);
    if (i === 1) selectSession(s);
  }, [readSession, selectSession]);

  // A list of sessions as a choice; picking one goes to offerSession.
  const pickSession = useCallback(async (name: string, prompt: string, list: SessionSummary[]) => {
    const game = gameRef.current;
    if (!game) return;
    if (!list.length) { game.say(name, 'This shelf is empty.'); return; }
    const shown = list.slice(0, 12);
    const i = await game.choose(name, prompt, shown.map(s => ({ label: sessionLabel(s), description: s.preview.slice(0, 70) })));
    if (i !== null) offerSession(shown[i]);
  }, [offerSession]);

  const newChat = useCallback(() => {
    setActiveSessionId(ws.sessionId);
    setMessages([]);
    streamingIdRef.current = null;
    if (ws.sessionId) {
      ws.call('session/load_context', { sessionId: ws.sessionId, messages: [] }).catch(() => {});
      saveCache(ws.sessionId, []);
    }
    gameRef.current?.showBanner('A NEW TALE');
  }, [ws, streamingIdRef, setMessages]);

  // ---- prompting ----

  const doSend = useCallback(async (text: string) => {
    if (!ws.sessionId) return;
    const game = gameRef.current;
    setMessages(prev => [...prev, { id: nextId(), role: 'user', content: text, timestamp: Date.now() }]);
    setPending(true);
    rawRef.current = '';
    streamActiveRef.current = true;
    game?.openStream(latest.current.agentName.toUpperCase());
    try {
      const resp = await ws.call('session/prompt', { sessionId: ws.sessionId, prompt: [{ type: 'text', text }] });
      if (streamingIdRef.current) {
        const sid = streamingIdRef.current;
        streamingIdRef.current = null;
        setMessages(prev => prev.map(m => m.id === sid ? { ...m, streaming: false } : m));
      }
      if (resp.error && resp.error.message !== 'timeout') {
        game?.say('LLAMINGTON', `Something went wrong. ${resp.error.message}`);
      }
    } finally {
      if (streamActiveRef.current) {
        streamActiveRef.current = false;
        game?.finalizeStream(scrollOf(rawRef.current));
      }
      setPending(false);
      refreshSessions();
    }
  }, [ws, streamingIdRef, setMessages, refreshSessions]);

  const submit = useCallback(() => {
    const text = input.trim();
    const game = gameRef.current;
    const mode = composer;
    if (!text) { setComposer(null); return; }
    setInput('');
    setComposer(null);
    if (mode === 'search') {
      const hits = searchSessions(latest.current.sessions, text);
      if (!hits.length) { game?.say('KEEPER', `Nothing in the archive mentions "${text.slice(0, 30)}".`); return; }
      pickSession('KEEPER', `${hits.length} tale${hits.length === 1 ? '' : 's'} mention "${text.slice(0, 24)}".`, hits);
      return;
    }
    if (text.startsWith('/')) {
      const [cmd] = text.split(/\s+/);
      if (cmd === '/help') {
        const cmds = latest.current.commands;
        const help = cmds.map(c => `/${c.name} ${c.description || ''}`).join('\n');
        game?.say('SPELLBOOK', help || 'No spells known.', cmds.length ? cmds.map(c => `- \`/${c.name}\` ${c.description || ''}`).join('\n') : null);
        return;
      }
      if (cmd === '/clear') { newChat(); return; }
    }
    doSend(text);
  }, [input, composer, doSend, newChat, pickSession]);

  // ---- server requests: permissions and questions ----

  useEffect(() => {
    const offReq = ws.onRequest(async (method, params, id) => {
      const game = gameRef.current;
      if (!game) return;
      // A request must be answerable at once: put the composer away (its
      // draft stays in `input`) so the input blocker lets the choice through.
      setComposer(null);
      if (method === 'session/request_permission') {
        const req = params as RequestPermissionRequest;
        const what = req.toolCall.title || req.toolCall.name;
        const detail = wardenDetail(req.toolCall.rawInput);
        const prompt = detail ? `Halt. Llamington wishes to ${what}:\n${detail}` : `Halt. Llamington wishes to ${what}. Allow it?`;
        const options = req.options.map(o => ({ label: o.label, description: o.description }));
        const inspect = options.length;
        options.push({ label: 'Inspect', description: 'Read the full request on a scroll first.' });
        const tc: ToolCallState = {
          id: req.toolCall.toolCallId, title: req.toolCall.name, kind: req.toolCall.kind || '',
          status: 'pending', rawInput: req.toolCall.rawInput || '', rawOutput: '', expanded: true,
        };
        let i: number | null;
        for (;;) {
          i = await game.choose('GATE WARDEN', prompt, options, true);
          if (i !== inspect) break;
          await readScroll({ kind: 'inspect', title: `THE WARDEN'S WRIT: ${what.toUpperCase()}`, tc });
        }
        if (i === null) ws.sendResponse(id, { outcome: { type: 'cancelled' } });
        else ws.sendResponse(id, { outcome: { type: 'selected', optionId: req.options[i].id } });
      } else if (method === 'session/ask_user_question') {
        const req = params as AskUserQuestionRequest;
        const answers: Record<string, string> = {};
        for (const q of req.questions) {
          const i = await game.choose(q.header.toUpperCase().slice(0, 20) || 'QUESTION', q.question,
            q.options.map(o => ({ label: o.label, description: o.description })), true);
          if (i === null) { ws.sendResponse(id, { cancelled: true }); return; }
          answers[q.question] = q.options[i].label;
        }
        ws.sendResponse(id, { answers });
      }
    });
    return () => { offReq(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // ---- session updates: reducer for state, direct taps for game beats ----

  useEffect(() => {
    const offMsg = ws.onMessage((update) => {
      handleUpdate(update);
      const game = gameRef.current;
      if (!game) return;
      switch (update.sessionUpdate) {
        case Update.AgentMessageChunk: {
          const text = (update.content as { text?: string } | undefined)?.text;
          if (!text) break;
          if (!streamActiveRef.current) {
            streamActiveRef.current = true;
            rawRef.current = '';
            game.openStream(latest.current.agentName.toUpperCase());
            game.sendHome('guide');
          }
          rawRef.current += text;
          game.setStreamText(toPlain(rawRef.current).text);
          break;
        }
        case Update.AgentMessage: {
          if (streamActiveRef.current) {
            streamActiveRef.current = false;
            game.finalizeStream(scrollOf(rawRef.current));
            setSrText(toPlain(rawRef.current).text);
          }
          break;
        }
        case Update.ToolCall:
        case Update.ToolCallUpdate: {
          const st = update.status || 'pending';
          const tcId = update.toolCallId || '';
          const kind = update.kind || '', title = update.title || '';
          const raw = typeof update.rawInput === 'string' ? update.rawInput : update.rawInput ? JSON.stringify(update.rawInput) : '';
          if (raw && !toolInputsRef.current.has(tcId)) toolInputsRef.current.set(tcId, raw);
          if (streamActiveRef.current && rawRef.current) {
            streamActiveRef.current = false;
            game.finalizeStream(scrollOf(rawRef.current));
          }
          if (st === 'completed' || st === 'failed') {
            game.setGuideBubble('work');
            if (!toolsDoneRef.current.has(tcId)) {
              toolsDoneRef.current.add(tcId);
              game.finishWork(st === 'completed', toolLabel(title, toolInputsRef.current.get(tcId) || ''));
            } else {
              game.sendHome('guide');
            }
          } else {
            game.setGuideBubble('cast', castGlyph(kind, title));
            game.setGuideWork(workFx(kind, title));
            const spot = errandFor(kind, title);
            const at = spot ? TOWN.errands[spot] : undefined;
            if (at) game.errand('guide', at, at.dir);
          }
          break;
        }
        case Update.CommandOutput: {
          const text = (update.content as { text?: string } | undefined)?.text;
          if (text) game.say('TOWN CRIER', toPlain(text).text, scrollOf(text));
          break;
        }
      }
    });
    return () => { offMsg(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // ---- game lifecycle ----

  useEffect(() => {
    const canvas = canvasRef.current, host = hostRef.current;
    if (!canvas || !host) return;
    const game = new Game(canvas, host, MAPS, 'town', {
      onTalk: (id) => talkRef.current(id),
      onUse: (id) => useRef_.current(id),
      onLog: () => setScroll({ kind: 'transcript' }),
      onScroll: (title, md) => setScroll({ kind: 'reply', title, md }),
    });
    gameRef.current = game;
    const hour = new URLSearchParams(window.location.search).get('hour');
    if (hour !== null && hour !== '' && !Number.isNaN(Number(hour))) game.setHour(Number(hour));
    game.start();
    return () => { game.stop(); gameRef.current = null; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    gameRef.current?.setInputBlocker(() => scroll !== null || composer !== null);
  }, [scroll, composer]);

  // One face for the canvas and the DOM: load the pixel font, then bake it
  // into the text atlas. Until then the built-in bitmap font draws.
  useEffect(() => {
    let cancelled = false;
    try {
      const face = new FontFace('MinecraftStandard', `url(${fontUrl})`);
      document.fonts.add(face);
      face.load().then(() => { if (!cancelled) installTrueTypeAtlas('MinecraftStandard'); }).catch(() => {});
    } catch { /* no FontFace API: keep the bitmap font */ }
    return () => { cancelled = true; };
  }, []);

  useEffect(() => {
    gameRef.current?.setHud({
      model, tokens: contextTokens, maxTokens, connected: ws.connected, pending,
      label: activeSessionId ? `session ${activeSessionId.slice(0, 8)}` : '',
    });
  }, [model, contextTokens, maxTokens, ws.connected, pending, activeSessionId]);

  useEffect(() => { gameRef.current?.setPlan(planView(plan)); }, [plan]);

  // The streamed reply is headed with the agent's name; give it his face.
  useEffect(() => { gameRef.current?.setPortrait(agentName.toUpperCase(), 'guide'); }, [agentName]);

  useEffect(() => {
    gameRef.current?.setLitHouses(litHouses(sessions, TOWN.houses.length));
  }, [sessions]);

  useEffect(() => {
    const game = gameRef.current;
    if (!game) return;
    if (!pending) { game.setGuideBubble(null); game.setGuideWork(null); game.sendHome('guide'); }
    else if (!game.streamOpen()) game.setGuideBubble('work');
  }, [pending]);

  useEffect(() => {
    gameRef.current?.setNpcs(apprenticeNpcs(apprentices(messages, TOWN.benches.length), TOWN));
  }, [messages]);

  useEffect(() => {
    if (composer) requestAnimationFrame(() => taRef.current?.focus());
  }, [composer]);

  useEffect(() => {
    if (scroll) return;
    const waiters = scrollWaitersRef.current;
    scrollWaitersRef.current = [];
    for (const w of waiters) w();
  }, [scroll]);

  useEffect(() => {
    if (!scroll) return;
    const h = (e: KeyboardEvent): void => { if (e.key === 'Escape') { e.stopImmediatePropagation(); setScroll(null); } };
    window.addEventListener('keydown', h, true);
    return () => window.removeEventListener('keydown', h, true);
  }, [scroll]);

  // ---- world interactions ----

  const handleTalk = useCallback(async (id: string) => {
    const game = gameRef.current;
    if (!game) return;
    const L = latest.current;
    if (id === 'guide') {
      if (!ws.sessionId) { game.say('LLAMINGTON', 'The wind carries no voice. Wait for the signal to return.'); return; }
      if (L.pending) {
        const i = await game.choose('LLAMINGTON', 'I am still working on your last request.', [
          { label: 'Listen', description: 'Return to the reply in progress.' },
          { label: 'Interrupt', description: 'Cancel the current turn.' },
          { label: 'Leave', description: 'Come back later.' },
        ]);
        if (i === 0 && !game.resumeStream()) game.say('LLAMINGTON', 'Give me a moment more.');
        if (i === 1) ws.notify('session/cancel', { sessionId: ws.sessionId });
        return;
      }
      setComposer('prompt');
      return;
    }
    if (id === 'keeper') {
      const i = await game.choose('KEEPER', 'Welcome to the archive. What do you seek?', [
        { label: 'The latest tale', description: 'The most recent conversation.' },
        { label: 'Search by word', description: 'Find tales whose opening mentions a word.' },
        { label: 'The manuscripts', description: 'Artifacts, illuminated.' },
        { label: 'Nothing, thank you' },
      ]);
      if (i === 0) {
        const latestTale = shelfSessions(L.sessions, 'week').concat(shelfSessions(L.sessions, 'month'), shelfSessions(L.sessions, 'old'))[0];
        if (latestTale) offerSession(latestTale); else game.say('KEEPER', 'The archive is empty. Go and make a tale.');
      }
      if (i === 1) setComposer('search');
      if (i === 2) handleUse('shelf-manuscripts');
      return;
    }
    if (id === 'innkeeper') { handleUse('bar'); return; }
    if (id === 'sage') { handleUse('shrine'); return; }
    if (id === 'guildmaster') {
      const list = apprentices(L.messages, 8);
      const working = list.filter(a => a.status !== 'completed' && a.status !== 'failed').length;
      game.say('GUILDMASTER', list.length
        ? `${list.length} apprentice${list.length === 1 ? '' : 's'} on the roster this tale, ${working} still out. Read the board for their reports.`
        : 'No apprentices have been sent out this tale. Ask Llamington to delegate something.');
      return;
    }
    if (id === 'cat') { game.say('CAT', 'Mrrp.'); return; }
    if (id === 'smith') { handleUse('forge'); return; }
    if (id.startsWith('apprentice:')) {
      const tcId = id.slice('apprentice:'.length);
      const a = apprentices(L.messages, TOWN.benches.length).find(x => x.toolCallId === tcId);
      if (!a) return;
      if (a.status === 'completed') {
        const p = toPlain(a.rawOutput || 'Done. Nothing to report.');
        game.say(a.name, p.text, p.hasScroll || a.rawOutput.length > 400 ? a.rawOutput : null);
        return;
      }
      if (a.status === 'failed') { game.say(a.name, 'I... could not finish it. Sorry.'); return; }
      const task = toPlain(a.rawInput).text;
      game.say(a.name, `Working on it.\n\n${task}`);
    }
  }, [ws, offerSession]);

  const handleUse = useCallback(async (id: string) => {
    const game = gameRef.current;
    if (!game) return;
    const L = latest.current;
    switch (id) {
      case 'sign': game.say('SIGNPOST', HELP); return;
      case 'well': {
        const mp = L.maxTokens
          ? `${manaLeft(L.contextTokens, L.maxTokens).toLocaleString()} of ${L.maxTokens.toLocaleString()} drops of mana remain; ${L.contextTokens.toLocaleString()} have been drawn into the context.`
          : 'The water is still. No mana has been drawn yet.';
        game.say('THE WELL', `You peer in. ${mp}`);
        return;
      }
      case 'farm': game.say('INFERENCE FARM', `The racks hum. ${L.model ? `A ${L.model} is running.` : 'Nothing is running.'}`); return;
      case 'guild': {
        const list = apprentices(L.messages, 8);
        if (!list.length) { game.say('GUILD HALL', 'The hall is quiet. Apprentices appear on the benches when Llamington delegates work.'); return; }
        game.say('GUILD HALL', list.map(a => `• ${a.name}: ${a.status}`).join('\n'));
        return;
      }
      case 'bar': {
        const i = await game.choose('INNKEEPER', 'Welcome, traveller. What will it be?', [
          { label: 'A fresh room', description: 'Start a new tale; the current one is put away.' },
          { label: 'The menu', description: 'Spells Llamington knows: the slash commands.' },
          { label: 'Nothing, thank you' },
        ]);
        if (i === 0) {
          const j = await game.choose('INNKEEPER', 'A fresh room? Your current tale will be put away.', [{ label: 'Yes, a new tale' }, { label: 'Not now' }]);
          if (j === 0) newChat();
        }
        if (i === 1) handleUse('menu');
        return;
      }
      case 'menu': {
        const cmds = L.commands;
        if (!cmds.length) { game.say('MENU', 'The board is blank. Llamington knows no spells here.'); return; }
        const i = await game.choose('MENU', 'Spells on the board. Order one.', cmds.slice(0, 40).map(c => ({
          label: `/${c.name}${c.args ? ' ...' : ''}`.slice(0, 28), description: c.description?.slice(0, 70),
        })));
        if (i === null) return;
        const c = cmds[i];
        if (c.args) { setInput(`/${c.name} `); setComposer('prompt'); }
        else if (L.pending) game.say('INNKEEPER', 'Llamington is busy. Order again when he is back.');
        else doSend(`/${c.name}`);
        return;
      }
      case 'forge': {
        const items = forgedItems(L.messages);
        if (!items.length) {
          game.say('SMITH', 'Cold iron so far this tale. When Llamington changes a file, he hammers it out on my anvil, and I keep the ledger.');
          return;
        }
        const shown = items.slice(0, 12);
        const i = await game.choose('SMITH', `${items.length} piece${items.length === 1 ? '' : 's'} reforged this tale. Which shall I show you?`,
          shown.map(tc => ({
            label: toolLabel(tc.title, tc.rawInput, 26),
            description: `${tc.title}, ${tc.status === 'completed' ? 'done' : tc.status}`,
          })));
        if (i === null) return;
        const tc = shown[i];
        setScroll({ kind: 'inspect', title: `THE FORGE: ${toolLabel(tc.title, tc.rawInput, 40).toUpperCase()}`, tc });
        return;
      }
      case 'inn-table': game.say('TABLE', 'A ring from a mug. Someone sat here a long while.'); return;
      case 'barrel': game.say('BARREL', 'It sloshes. Best not.'); return;
      case 'shrine': {
        const resp = await ws.call('memory_list', { limit: 40 });
        if (resp.error) { game.say('SAGE', 'The shrine is silent. Llamington keeps no memories in this place.'); return; }
        const list = (resp.result as MemoryListResult | null)?.entries ?? [];
        if (!list.length) { game.say('SAGE', 'The shrine is empty. Nothing has been remembered yet.'); return; }
        const i = await game.choose('SHRINE', `${list.length} memor${list.length === 1 ? 'y rests' : 'ies rest'} here. F fact, P preference, D decision, T task, E episode.`,
          list.map(e => ({ label: memoryLabel(e), description: (e.tags ?? []).join(', ') || e.kind })));
        if (i === null) return;
        const text = memoryText(list[i]);
        game.say(list[i].kind.toUpperCase(), text, text.length > 1400 ? list[i].content : null);
        return;
      }
      case 'roster': {
        const list = apprentices(L.messages, 8);
        if (!list.length) { game.say('ROSTER', 'The board is bare. No apprentices have been sent out this tale.'); return; }
        const i = await game.choose('ROSTER', 'Apprentices of this tale.', list.map(a => ({ label: a.name.slice(0, 26), description: a.status })));
        if (i !== null) game.openBook(apprenticeBook(list[i]));
        return;
      }
      case 'guild-table': game.say('LONG TABLE', 'Crumbs, quills, and a half-finished map of somewhere.'); return;
      case 'guild-desk': game.say('WRITING DESK', 'Apprentice notes in three different hands. None of them finished the sentence.'); return;
      case 'keeper-counter': handleTalk('keeper'); return;
      case 'desk': game.say('READING DESK', 'A candle, a quill, and a stack of blank pages. Pick a tale from the shelves and read it here.'); return;
      case 'shelf-week': pickSession('RECENT TALES', 'Tales from the last seven days.', shelfSessions(L.sessions, 'week')); return;
      case 'shelf-month': pickSession('THIS MOON', 'Tales from the last thirty days.', shelfSessions(L.sessions, 'month')); return;
      case 'shelf-old': pickSession('OLDER TALES', 'Dusty volumes, older than a moon.', shelfSessions(L.sessions, 'old')); return;
      case 'shelf-manuscripts': {
        const resp = await ws.call('artifact_list', {});
        if (resp.error) { game.say('KEEPER', `The shelves are locked. ${resp.error.message}`); return; }
        const list = (resp.result as ArtifactListResult | null)?.artifacts ?? [];
        if (!list.length) { game.say('KEEPER', 'The shelves are empty. Ask Llamington to write an artifact.'); return; }
        const sorted = [...list].sort((a, b) => b.updatedAt.localeCompare(a.updatedAt)).slice(0, 12);
        const i = await game.choose('KEEPER', `The shelves hold ${list.length} scroll${list.length === 1 ? '' : 's'}. Which one?`,
          sorted.map(a => ({ label: a.title.slice(0, 28), description: (a.tags ?? []).join(', ') || a.scope })));
        if (i !== null) window.open(`/artifact/${sorted[i].uuid}`, '_blank', 'noopener');
        return;
      }
      case 'board': {
        const resp = await ws.call('workflow_list', {});
        if (resp.error) { game.say('QUEST BOARD', 'The board is bare. Workflows are not available here.'); return; }
        const list = (resp.result as WorkflowListResult | null)?.instances ?? [];
        if (!list.length) { game.say('QUEST BOARD', 'No quests are posted.'); return; }
        const lines = list.slice(0, 10).map(w => `• ${w.definition} (${w.status}) at ${w.currentState}`);
        game.say('QUEST BOARD', lines.join('\n'));
        return;
      }
    }
    if (id.startsWith('house-')) {
      const idx = Number(id.slice('house-'.length));
      const s = houseSessions(L.sessions, TOWN.houses.length)[idx];
      if (!s) { game.say('HOUSE', 'Nobody lives here yet.'); return; }
      const when = new Date(s.startTime).toLocaleString();
      const i = await game.choose('HOUSE', `${when}: "${s.preview.slice(0, 60)}"`, [
        { label: 'Enter', description: 'Load this session and continue it.' }, { label: 'Leave' },
      ]);
      if (i === 0) selectSession(s);
    }
  }, [ws, newChat, selectSession, pickSession, doSend]);

  talkRef.current = handleTalk;
  useRef_.current = handleUse;

  const onKey = (e: React.KeyboardEvent<HTMLTextAreaElement>): void => {
    // Stop the key reaching the game's window listener: by the time it
    // bubbles there the textarea has unmounted and Enter would count as an
    // act press on whatever scene the send just opened.
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); e.stopPropagation(); submit(); }
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); setComposer(null); }
  };

  const lastReply = [...messages].reverse().find(m => m.role === 'assistant' && m.content);

  return (
    <div className="rpg-root">
      <div className="rpg-stage" ref={hostRef}>
        <canvas ref={canvasRef} className="rpg-screen" width={256} height={224} aria-label="Llamington town" />
        {composer && (
          <div className="rpg-composer">
            <div className="rpg-nameplate">{composer === 'search' ? 'ASK THE KEEPER' : 'YOU'}</div>
            <div className="rpg-composer-inner">
              <textarea
                ref={taRef}
                value={input}
                onChange={e => setInput(e.target.value)}
                onKeyDown={onKey}
                placeholder={composer === 'search' ? 'A word from the tale you seek...' : 'What do you ask of Llamington?'}
                aria-label="Prompt"
              />
              <div className="rpg-composer-foot">
                <span>ENTER send · ESC close</span>
                <span>{commands.length ? '/help' : ''}</span>
              </div>
            </div>
          </div>
        )}
      </div>
      <div className="rpg-hint">
        <b>ARROWS / WASD</b> move · <b>Z / SPACE</b> talk · <b>X</b> quest log · <b>L</b> scroll / transcript · <b>T</b> text speed · <b>M</b> sound · <a href="/">back to chat</a>
      </div>
      <div className="rpg-sr" aria-live="polite">{srText}</div>
      {scroll && (
        <div className="rpg-scroll-backdrop" onClick={() => setScroll(null)}>
          <div className="rpg-scroll" role="dialog" aria-modal="true" onClick={e => e.stopPropagation()}>
            <div className="rpg-scroll-inner">
              <div className="rpg-scroll-head">
                <span>{scroll.kind === 'transcript' ? 'THE TRANSCRIPT' : scroll.title}</span>
                <button onClick={() => setScroll(null)}>CLOSE (ESC)</button>
              </div>
              <div className="rpg-scroll-body">
                {scroll.kind === 'reply' && <Markdown content={scroll.md} />}
                {scroll.kind === 'inspect' && (scroll.tc.rawInput
                  ? <ToolDetails tc={scroll.tc} />
                  : <p>The writ is blank: the request carries no arguments.</p>)}
                {scroll.kind === 'transcript' && (messages.length === 0
                  ? <p>Nothing has been said yet.</p>
                  : messages.map(m => <Turn key={m.id} m={m} who={agentName} />))}
                {scroll.kind === 'transcript' && !lastReply && null}
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function Turn({ m, who }: { m: ChatMessage; who: string }) {
  if (m.role === 'user') {
    return <div className="rpg-turn"><div className="rpg-turn-who">YOU</div><div className="rpg-turn-user">{m.content}</div></div>;
  }
  if (m.role === 'assistant') {
    return <div className="rpg-turn"><div className="rpg-turn-who">{who.toUpperCase()}</div><Markdown content={m.content} /></div>;
  }
  if (m.role === 'tool' && m.toolCall) {
    return <div className="rpg-turn"><div className="rpg-turn-who">✦ {m.toolCall.title} · {m.toolCall.status}</div></div>;
  }
  if (m.role === 'command') {
    return <div className="rpg-turn"><div className="rpg-turn-who">TOWN CRIER</div><Markdown content={m.content} /></div>;
  }
  return null;
}
