import { computed, getCurrentInstance, onUnmounted } from 'vue'
import { defineStore } from 'pinia'

import { agentEventStreamUrl, listAgentEvents } from '@/api/caseDesigner'
import type { AgentEvent, AgentStreamEvent } from '@/api/caseDesigner'

import { useCaseDesignerStore } from './caseDesigner'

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

  async function replay(): Promise<void> {
    if (!sessionId) return
    const response = await listAgentEvents(sessionId, lastSeq.value)
    for (const event of response.items) {
      if (event.seq <= lastSeq.value) continue
      if (event.seq !== lastSeq.value + 1) break
      appendNext(event)
    }
  }

  async function apply(event: AgentEvent): Promise<void> {
    if (event.seq <= lastSeq.value) return
    if (event.seq > lastSeq.value + 1) await replay()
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
    current.onmessage = (message) => {
      void receive(message.data)
    }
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
