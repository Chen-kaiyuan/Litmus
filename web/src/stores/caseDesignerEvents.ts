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

export const useCaseDesignerEventsStore = defineStore('caseDesignerEvents', () => {
  const designer = useCaseDesignerStore()
  const events = computed(() => designer.events)
  const lastSeq = computed(() => events.value[events.value.length - 1]?.seq ?? 0)

  let sessionId: string | null = null
  let source: EventSource | null = null
  let queue: Promise<void> = Promise.resolve()

  function appendNext(event: AgentEvent): void {
    if (event.seq === lastSeq.value + 1) designer.events.push(event)
  }

  async function replay(targetSeq: number): Promise<void> {
    const replaySessionId = sessionId
    if (!replaySessionId) return
    while (sessionId === replaySessionId && lastSeq.value < targetSeq) {
      const previousSeq = lastSeq.value
      const response = await listAgentEvents(replaySessionId, previousSeq)
      if (sessionId !== replaySessionId) return
      for (const event of response.items) {
        if (event.seq <= lastSeq.value) continue
        if (event.seq !== lastSeq.value + 1) break
        appendNext(event)
      }
      if (lastSeq.value === previousSeq) return
    }
  }

  async function apply(event: AgentEvent): Promise<void> {
    if (event.seq <= lastSeq.value) return
    if (event.seq > lastSeq.value + 1) await replay(event.seq)
    appendNext(event)
  }

  function receive(data: string): Promise<void> {
    const event = JSON.parse(data) as AgentStreamEvent
    if (event.kind !== 'agent_event') return Promise.resolve()
    queue = queue.then(() => apply(event))
    return queue
  }

  function open(): void {
    if (!sessionId) return
    const currentSessionId = sessionId
    const afterSeq = lastSeq.value > 0 ? lastSeq.value : undefined
    const current = new EventSource(agentEventStreamUrl(currentSessionId, afterSeq))
    source = current
    const handleMessage = (message: Event): void => {
      void receive((message as MessageEvent<string>).data)
    }
    current.onmessage = handleMessage
    for (const type of persistentEventTypes) current.addEventListener(type, handleMessage)
    current.onerror = () => {
      current.close()
      if (source === current && sessionId === currentSessionId) open()
    }
  }

  function close(): void {
    sessionId = null
    source?.close()
    source = null
  }

  function start(id: string): void {
    close()
    sessionId = id
    designer.events = []
    open()
  }

  if (getCurrentInstance()) onUnmounted(close)

  return { events, lastSeq, start, receive, close }
})
