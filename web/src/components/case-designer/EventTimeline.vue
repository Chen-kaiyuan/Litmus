<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import type { AgentEvent } from '@/api/caseDesigner'
import type { components } from '@/api/schema'

type AssistantDelta = components['schemas']['AssistantDeltaInfo']

const props = withDefaults(defineProps<{
  events: AgentEvent[]
  delta?: AssistantDelta | null
}>(), {
  delta: null,
})

const orderedEvents = computed(() => {
  const bySeq = new Map<number, AgentEvent>()
  for (const event of props.events) {
    if (!bySeq.has(event.seq)) bySeq.set(event.seq, event)
  }
  return [...bySeq.values()].sort((left, right) => left.seq - right.seq)
})

const draftRunId = ref('')
const draftText = ref('')

watch(() => props.delta, (delta) => {
  if (!delta) return
  if (draftRunId.value !== delta.run_id) draftRunId.value = delta.run_id
  draftText.value = delta.delta
}, { flush: 'sync' })

watch(
  () => props.events.map((event) => `${event.seq}:${event.type}:${event.run_id ?? ''}`).join('|'),
  () => {
    const committed = [...props.events].reverse().find((event) =>
      event.type === 'assistant.message' && event.run_id === draftRunId.value,
    )
    if (committed) draftText.value = ''
  },
  { flush: 'sync' },
)

function eventClass(type: string): string {
  return type.replace(/[^a-zA-Z0-9_-]/g, '-')
}

function contentText(content: unknown): string {
  if (!Array.isArray(content)) return ''
  return content.map((part) => {
    if (part && typeof part === 'object' && 'text' in part) {
      const text = (part as { text?: unknown }).text
      return typeof text === 'string' ? text : ''
    }
    return ''
  }).join('')
}

function eventText(event: AgentEvent): string {
  if (event.type === 'message.user' && typeof event.payload.input === 'string') {
    return event.payload.input
  }
  if (event.type === 'assistant.message') {
    return contentText(event.payload.content)
  }
  if (event.payload.result && typeof event.payload.result === 'object') {
    const result = event.payload.result as { content?: unknown }
    if (typeof result.content === 'string') return result.content
  }
  return JSON.stringify(event.payload, null, 2)
}

function isDryRun(event: AgentEvent): boolean {
  return event.type === 'run.created' && event.payload.dry_run === true
}
</script>

<template>
  <section class="event-timeline" aria-label="会话事件时间线">
    <h2>事件时间线</h2>
    <ol class="semantic-events">
      <li
        v-for="event in orderedEvents"
        :key="event.seq"
        class="semantic-event"
        :class="`event--${eventClass(event.type)}`"
      >
        <header>
          <span class="event-seq">#{{ event.seq }}</span>
          <strong class="event-type">{{ event.type }}</strong>
          <span v-if="event.run_id" class="event-run">Run {{ event.run_id }}</span>
          <span v-if="isDryRun(event)" class="dry-run-badge">Dry-run · 仅模拟</span>
        </header>
        <pre class="event-content">{{ eventText(event) }}</pre>
      </li>
    </ol>
    <p v-if="orderedEvents.length === 0" class="empty">暂无语义事件</p>
    <article v-if="draftText" class="assistant-draft" aria-live="polite">
      <strong>当前助手草稿 · Run {{ draftRunId }}</strong>
      <p>{{ draftText }}</p>
    </article>
  </section>
</template>

<style scoped>
.event-timeline,
.semantic-events {
  display: grid;
  gap: 10px;
}

.event-timeline h2 {
  margin: 0;
}

.semantic-events {
  padding: 0;
  margin: 0;
  list-style: none;
}

.semantic-event,
.assistant-draft {
  padding: 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.semantic-event header {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}

.event-seq,
.event-run {
  color: var(--el-text-color-secondary);
  font-family: monospace;
}

.event-content,
.assistant-draft p {
  margin: 8px 0 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: inherit;
}

.dry-run-badge {
  padding: 2px 8px;
  color: var(--el-color-warning-dark-2);
  background: var(--el-color-warning-light-8);
  border-radius: 4px;
  font-weight: 600;
}

.assistant-draft {
  border-color: var(--el-color-primary-light-5);
  background: var(--el-color-primary-light-9);
}

.empty {
  color: var(--el-text-color-secondary);
}
</style>
