// useMessages: manages the chat message list, streaming state, and all
// session-update handling (tool calls, context info, plan, agent metadata).

import { useCallback, useRef, useState } from 'react';
import type {
  ChatMessage, SessionUpdate, ToolCallState, InitializeResponse,
  PlanState, SlashCommand,
} from './types';
import { Update } from './types';

let msgCounter = 0;
export function nextId(): string { return `m-${++msgCounter}-${Date.now().toString(36)}`; }

/** Coerce a server-provided raw value to a string. */
function asString(v: unknown): string {
  if (v == null) return '';
  if (typeof v === 'string') return v;
  try { return JSON.stringify(v); } catch { return String(v); }
}

export function useMessages() {
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [commands, setCommands] = useState<SlashCommand[]>([]);
  const [agentName, setAgentName] = useState('Llamington');
  const [model, setModel] = useState('');
  const [contextTokens, setContextTokens] = useState(0);
  const [maxTokens, setMaxTokens] = useState(0);
  const [plan, setPlan] = useState<PlanState | null>(null);
  const [planCollapsed, setPlanCollapsed] = useState(false);
  const streamingIdRef = useRef<string | null>(null);

  const handleUpdate = useCallback((update: SessionUpdate & { __initialize__?: never }) => {
    if ((update as { sessionUpdate: string }).sessionUpdate === '__initialize__') {
      const init = update.content as unknown as InitializeResponse;
      if (init?.agentCapabilities?.commands) setCommands(init.agentCapabilities.commands);
      if (init?.agentInfo?.name) setAgentName(init.agentInfo.name);
      if (init?.model) setModel(init.model);
      return;
    }

    switch (update.sessionUpdate) {
      case Update.AgentMessageChunk: {
        const text = (update.content as { type: string; text?: string } | undefined)?.text;
        if (!text) break;
        // Capture the streaming id (and assign a new one if needed) SYNCHRONOUSLY,
        // before the setMessages updater runs. Reading streamingIdRef inside the
        // updater is racy: React may batch this update with the trailing
        // AgentMessage (finalize) update, whose handler clears streamingIdRef
        // synchronously. When those batched updaters then run, this chunk's
        // updater would see a null ref and spin up a brand-new streaming message
        // — rendering the tail of the response as a separate output block.
        // Capturing/assigning the id here keeps the chunk attached to the right
        // message regardless of batching order.
        let id = streamingIdRef.current;
        if (!id) {
          id = nextId();
          streamingIdRef.current = id;
        }
        setMessages(prev => {
          if (prev.find(m => m.id === id)) {
            return prev.map(m => m.id === id ? { ...m, content: m.content + text } : m);
          }
          return [...prev, { id, role: 'assistant', content: text, timestamp: Date.now(), streaming: true }];
        });
        break;
      }
      case Update.AgentMessage: {
        const id = streamingIdRef.current;
        streamingIdRef.current = null;
        if (id) {
          setMessages(prev => prev.map(m => m.id === id ? { ...m, streaming: false } : m));
        }
        break;
      }
      case Update.ToolCall:
      case Update.ToolCallUpdate: {
        const tc: ToolCallState = {
          id: update.toolCallId || '',
          title: update.title || '',
          kind: update.kind || '',
          status: (update.status as ToolCallState['status']) || 'pending',
          rawInput: asString(update.rawInput),
          rawOutput: asString(update.rawOutput),
          expanded: false,
        };
        const streamId = streamingIdRef.current;
        if (streamId) streamingIdRef.current = null;
        setMessages(prev => {
          const idx = prev.findIndex(m => m.toolCall?.id === tc.id);
          if (idx >= 0) {
            const m = prev[idx];
            return prev.map(x => x.id === m.id
              ? { ...x, toolCall: { ...(x.toolCall as ToolCallState), ...tc, rawOutput: tc.rawOutput || x.toolCall?.rawOutput || '', expanded: x.toolCall?.expanded ?? false } }
              : x);
          }
          let next = prev;
          if (streamId) next = next.map(m => m.id === streamId ? { ...m, streaming: false } : m);
          return [...next, { id: nextId(), role: 'tool', content: '', timestamp: Date.now(), toolCall: tc }];
        });
        break;
      }
      case Update.CommandOutput: {
        const text = (update.content as { text?: string })?.text;
        if (text) setMessages(prev => [...prev, { id: nextId(), role: 'command', content: text, timestamp: Date.now() }]);
        break;
      }
      case Update.ContextInfo: {
        if (update.estimatedTokens) setContextTokens(update.estimatedTokens);
        if (update.maxTokens) setMaxTokens(update.maxTokens);
        if (update.model) setModel(update.model);
        break;
      }
      case Update.PlanUpdate: {
        const pu = update.content as PlanState | undefined;
        if (pu && pu.title && pu.steps && pu.steps.length > 0) {
          setPlan(pu);
          setPlanCollapsed(false);
        } else {
          setPlan(null);
        }
        break;
      }
    }
  }, []);

  const toggleTool = useCallback((msgId: string) => {
    setMessages(prev => prev.map(m =>
      m.id === msgId && m.toolCall
        ? { ...m, toolCall: { ...m.toolCall, expanded: !m.toolCall.expanded } }
        : m
    ));
  }, []);

  return {
    messages, setMessages,
    commands, agentName, model,
    contextTokens, maxTokens,
    plan, planCollapsed, setPlanCollapsed,
    streamingIdRef,
    handleUpdate, toggleTool,
  };
}
