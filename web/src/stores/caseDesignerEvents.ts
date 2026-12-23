import { computed, getCurrentInstance, onUnmounted } from 'vue'
import { defineStore } from 'pinia'

import { agentEventStreamUrl, listAgentEvents } from '@/api/caseDesigner'
import type { AgentEvent, AgentStreamEvent } from '@/api/caseDesigner'

import { useCaseDesignerStore } from './caseDesigner'

const persistentEventTypes = [
  'run.created',
  'message.user',
  'run.started',
  'session.context_ready',
  'assistant.message',
  'tool.completed',
  'tool.failed',
  'tool.simulated',
  'approval.requested',
  'approval.approved',
  'approval.rejected',
  'approval.expired',
  'approval.superseded',
  'plan.approved',
  'case.created',
  'session.file_added',
  'run.cancel_requested',
  'run.requeued',
  'run.superseded',
  'run.failed',
  'run.cancelled',
  'run.succeeded',
]

const INITIAL_RECONNECT_DELAY = 3000
const MAX_RECONNECT_DELAY = 30000

export const useCaseDesignerEventsStore = defineStore('caseDesignerEvents', () => {
  const designer = useCaseDesignerStore()
  const events = computed(() => designer.events)
  const lastSeq = computed(() => events.value[events.value.length - 1]?.seq ?? 0)

  let sessionId: string | null = null
  let source: EventSource | null = null
  let queue: Promise<void> = Promise.resolve()
  let generation = 0
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let reconnectDelay = INITIAL_RECONNECT_DELAY

  function appendNext(event: AgentEvent, expectedGeneration: number): void {
    if (generation === expectedGeneration && event.seq === lastSeq.value + 1) designer.events.push(event)
  }

  async function replay(targetSeq: number, expectedGeneration: number): Promise<void> {
    const replaySessionId = sessionId
    if (!replaySessionId || generation !== expectedGeneration) return
    while (
      generation === expectedGeneration &&
      sessionId === replaySessionId &&
      lastSeq.value < targetSeq
    ) {
      const previousSeq = lastSeq.value
      const response = await listAgentEvents(replaySessionId, previousSeq)
      if (generation !== expectedGeneration || sessionId !== replaySessionId) return
      for (const event of response.items) {
        if (event.seq <= lastSeq.value) continue
        if (event.seq !== lastSeq.value + 1) break
        appendNext(event, expectedGeneration)
      }
      if (lastSeq.value === previousSeq) return
    }
  }

  async function apply(event: AgentEvent, expectedGeneration: number): Promise<void> {
    if (generation !== expectedGeneration || event.seq <= lastSeq.value) return
    if (event.seq > lastSeq.value + 1) await replay(event.seq, expectedGeneration)
    appendNext(event, expectedGeneration)
  }

  function receive(data: string): Promise<void> {
    const event = JSON.parse(data) as AgentStreamEvent
    if (event.kind !== 'agent_event') return Promise.resolve()
    const expectedGeneration = generation
    const operation = queue.then(() => apply(event, expectedGeneration))
    queue = operation.catch(() => {})
    return operation
  }

  function open(expectedGeneration: number): void {
    if (!sessionId || generation !== expectedGeneration) return
    const currentSessionId = sessionId
    const afterSeq = lastSeq.value > 0 ? lastSeq.value : undefined
    const current = new EventSource(agentEventStreamUrl(currentSessionId, afterSeq))
    source = current
    const handleMessage = (message: Event): void => {
      if (source !== current || generation !== expectedGeneration) return
      void receive((message as MessageEvent<string>).data)
    }
    current.onmessage = handleMessage
    for (const type of persistentEventTypes) current.addEventListener(type, handleMessage)
    current.onerror = () => {
      current.close()
      if (source !== current || generation !== expectedGeneration || sessionId !== currentSessionId) return
      source = null
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        open(expectedGeneration)
      }, reconnectDelay)
      reconnectDelay = Math.min(reconnectDelay * 2, MAX_RECONNECT_DELAY)
    }
  }

  function close(): void {
    generation += 1
    sessionId = null
    source?.close()
    source = null
    if (reconnectTimer !== null) clearTimeout(reconnectTimer)
    reconnectTimer = null
    queue = Promise.resolve()
  }

  function start(id: string): void {
    close()
    sessionId = id
    reconnectDelay = INITIAL_RECONNECT_DELAY
    designer.events = []
    open(generation)
  }

  if (getCurrentInstance()) onUnmounted(close)

  return { events, lastSeq, start, receive, close }
})
