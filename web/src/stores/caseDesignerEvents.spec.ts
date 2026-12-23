import { createPinia, setActivePinia } from 'pinia'
import { createApp } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { listAgentEvents } from '@/api/caseDesigner'
import type { AgentEvent } from '@/api/caseDesigner'

import { useCaseDesignerEventsStore } from './caseDesignerEvents'

vi.mock('@/api/caseDesigner', () => ({
  listAgentEvents: vi.fn(),
  agentEventStreamUrl: vi.fn((sessionId: string, afterSeq?: number) => {
    const suffix = afterSeq === undefined ? '' : `?after_seq=${afterSeq}`
    return `/api/v1/agent-sessions/${sessionId}/events/stream${suffix}`
  }),
}))

class FakeEventSource {
  static instances: FakeEventSource[] = []

  readonly url: string
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  closed = false

  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
  }

  close(): void {
    this.closed = true
  }

  fail(): void {
    this.onerror?.(new Event('error'))
  }
}

function semanticEvent(seq: number): AgentEvent {
  return {
    kind: 'agent_event',
    id: `event-${seq}`,
    session_id: 'session-1',
    run_id: 'run-1',
    seq,
    type: `event.${seq}`,
    payload: { seq },
    created_at: '2026-12-24T00:00:00Z',
  }
}

const mockedListAgentEvents = vi.mocked(listAgentEvents)

describe('case designer event reconciliation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
    mockedListAgentEvents.mockResolvedValue({ items: [] })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('deduplicates events and replays a gap from the latest sequence', async () => {
    mockedListAgentEvents.mockResolvedValue({ items: [semanticEvent(3), semanticEvent(4)] })
    const store = useCaseDesignerEventsStore()
    store.start('session-1')

    expect(FakeEventSource.instances[0]?.url).toBe('/api/v1/agent-sessions/session-1/events/stream')

    for (const seq of [1, 2, 2, 4]) {
      await store.receive(JSON.stringify(semanticEvent(seq)))
    }

    expect(mockedListAgentEvents).toHaveBeenCalledTimes(1)
    expect(mockedListAgentEvents).toHaveBeenCalledWith('session-1', 2)
    expect(store.lastSeq).toBe(4)
    expect(store.events.map((event) => event.seq)).toEqual([1, 2, 3, 4])
    store.close()
  })

  it('closes an errored stream and reconnects with the latest after_seq', async () => {
    const store = useCaseDesignerEventsStore()
    store.start('session-1')
    await store.receive(JSON.stringify(semanticEvent(1)))
    await store.receive(JSON.stringify(semanticEvent(2)))
    const original = FakeEventSource.instances[0]!

    original.fail()

    expect(original.closed).toBe(true)
    expect(FakeEventSource.instances).toHaveLength(2)
    expect(FakeEventSource.instances[1]?.url).toBe(
      '/api/v1/agent-sessions/session-1/events/stream?after_seq=2',
    )
    store.close()
    expect(FakeEventSource.instances[1]?.closed).toBe(true)
  })

  it('closes its stream when the owning component unmounts', () => {
    const pinia = createPinia()
    const app = createApp({
      setup() {
        useCaseDesignerEventsStore().start('session-1')
        return () => null
      },
    })
    app.use(pinia)
    app.mount(document.createElement('div'))

    const source = FakeEventSource.instances[0]!
    app.unmount()

    expect(source.closed).toBe(true)
  })
})
