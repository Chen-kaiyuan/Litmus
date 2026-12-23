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
  private listeners = new Map<string, Array<(event: MessageEvent<string>) => void>>()

  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
  }

  addEventListener(type: string, listener: (event: MessageEvent<string>) => void): void {
    const listeners = this.listeners.get(type) ?? []
    listeners.push(listener)
    this.listeners.set(type, listeners)
  }

  emit(type: string, data: string): void {
    const message = new MessageEvent(type, { data })
    for (const listener of this.listeners.get(type) ?? []) listener(message)
  }

  listenerTypes(): string[] {
    return [...this.listeners.keys()]
  }

  close(): void {
    this.closed = true
  }

  fail(): void {
    this.onerror?.(new Event('error'))
  }
}

function semanticEvent(seq: number, type = `event.${seq}`, sessionId = 'session-1'): AgentEvent {
  return {
    kind: 'agent_event',
    id: `${sessionId}-event-${seq}`,
    session_id: sessionId,
    run_id: 'run-1',
    seq,
    type,
    payload: { seq },
    created_at: '2026-12-24T00:00:00Z',
  }
}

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
    vi.useRealTimers()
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

  it('receives every persistent semantic event through named EventSource listeners', async () => {
    const store = useCaseDesignerEventsStore()
    store.start('session-1')
    const source = FakeEventSource.instances[0]!

    for (const [index, type] of persistentEventTypes.entries()) {
      source.emit(type, JSON.stringify(semanticEvent(index + 1, type)))
    }

    await vi.waitFor(() => {
      expect(store.events.map((event) => event.type)).toEqual(persistentEventTypes)
    })
    expect(source.listenerTypes()).toEqual(persistentEventTypes)
    store.close()
  })

  it('replays more than one default page before applying a gapped event', async () => {
    const replayed = Array.from({ length: 102 }, (_, index) => semanticEvent(index + 2))
    mockedListAgentEvents.mockImplementation(async (_sessionId, afterSeq = 0, limit = 100) => ({
      items: replayed.filter((event) => event.seq > afterSeq).slice(0, limit),
    }))
    const store = useCaseDesignerEventsStore()
    store.start('session-1')
    await store.receive(JSON.stringify(semanticEvent(1)))

    await store.receive(JSON.stringify(semanticEvent(103)))

    expect(store.lastSeq).toBe(103)
    expect(store.events.map((event) => event.seq)).toEqual(
      Array.from({ length: 103 }, (_, index) => index + 1),
    )
    expect(new Set(store.events.map((event) => event.id)).size).toBe(103)
    expect(mockedListAgentEvents.mock.calls).toEqual([
      ['session-1', 1],
      ['session-1', 101],
    ])
    store.close()
  })

  it('recovers the receive queue after a replay failure', async () => {
    mockedListAgentEvents
      .mockRejectedValueOnce(new Error('replay failed'))
      .mockResolvedValueOnce({ items: [semanticEvent(2), semanticEvent(3)] })
    const store = useCaseDesignerEventsStore()
    store.start('session-1')
    await store.receive(JSON.stringify(semanticEvent(1)))

    await expect(store.receive(JSON.stringify(semanticEvent(3)))).rejects.toThrow('replay failed')
    await store.receive(JSON.stringify(semanticEvent(3)))

    expect(store.events.map((event) => event.seq)).toEqual([1, 2, 3])
    FakeEventSource.instances[0]!.emit('run.created', JSON.stringify(semanticEvent(4, 'run.created')))
    await vi.waitFor(() => expect(store.lastSeq).toBe(4))
    store.close()
  })

  it('starts a new session independently and ignores an old pending replay', async () => {
    let resolveReplay!: (value: { items: AgentEvent[] }) => void
    const pendingReplay = new Promise<{ items: AgentEvent[] }>((resolve) => {
      resolveReplay = resolve
    })
    mockedListAgentEvents.mockReturnValueOnce(pendingReplay)
    const store = useCaseDesignerEventsStore()
    store.start('session-old')
    const oldApply = store.receive(JSON.stringify(semanticEvent(2, 'run.created', 'session-old')))
    await vi.waitFor(() => expect(mockedListAgentEvents).toHaveBeenCalledWith('session-old', 0))

    store.start('session-new')
    let newApplied = false
    const newApply = store
      .receive(JSON.stringify(semanticEvent(1, 'run.created', 'session-new')))
      .then(() => {
        newApplied = true
      })
    const newAppliedBeforeOldReplay = await Promise.race([
      newApply.then(() => true),
      new Promise<boolean>((resolve) => setTimeout(() => resolve(newApplied), 0)),
    ])

    resolveReplay({ items: [semanticEvent(1, 'run.created', 'session-old')] })
    await Promise.all([oldApply, newApply])

    expect(newAppliedBeforeOldReplay).toBe(true)
    expect(store.events).toEqual([semanticEvent(1, 'run.created', 'session-new')])
    store.close()
  })

  it('closes an errored stream and reconnects with the latest after_seq', async () => {
    vi.useFakeTimers()
    const store = useCaseDesignerEventsStore()
    store.start('session-1')
    await store.receive(JSON.stringify(semanticEvent(1)))
    await store.receive(JSON.stringify(semanticEvent(2)))
    const original = FakeEventSource.instances[0]!

    original.fail()

    expect(original.closed).toBe(true)
    expect(FakeEventSource.instances).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(2999)
    expect(FakeEventSource.instances).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(FakeEventSource.instances).toHaveLength(2)
    expect(FakeEventSource.instances[1]?.url).toBe(
      '/api/v1/agent-sessions/session-1/events/stream?after_seq=2',
    )
    store.close()
    expect(FakeEventSource.instances[1]?.closed).toBe(true)
  })

  it('cancels pending reconnects on close and when starting another session', async () => {
    vi.useFakeTimers()
    const store = useCaseDesignerEventsStore()
    store.start('session-old')
    FakeEventSource.instances[0]!.fail()

    store.close()
    await vi.advanceTimersByTimeAsync(30000)
    expect(FakeEventSource.instances).toHaveLength(1)

    store.start('session-old')
    FakeEventSource.instances[1]!.fail()
    store.start('session-new')
    await vi.advanceTimersByTimeAsync(30000)

    expect(FakeEventSource.instances).toHaveLength(3)
    expect(FakeEventSource.instances[2]?.url).toBe('/api/v1/agent-sessions/session-new/events/stream')
    store.close()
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
