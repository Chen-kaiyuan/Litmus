<script setup lang="ts">
import { computed } from 'vue'

import { isSteps, isTags } from '@/utils/format'

// 冲突/版本 diff 的字段值渲染：tags → 标签组；steps → 有序清单；其余 → 文本
const props = defineProps<{ value: unknown }>()

const tags = computed(() => (isTags(props.value) && props.value.length > 0 ? props.value : null))
const steps = computed(() => (isSteps(props.value) && props.value.length > 0 ? props.value : null))
const text = computed(() => {
  const v = props.value
  if (v === null || v === undefined || v === '') return '—'
  if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') return String(v)
  return JSON.stringify(v)
})
</script>

<template>
  <span v-if="tags" class="value-tags">
    <el-tag v-for="tag in tags" :key="tag" size="small" disable-transitions>{{ tag }}</el-tag>
  </span>
  <ol v-else-if="steps" class="value-steps">
    <li v-for="(s, i) in steps" :key="i">
      <span class="value-step-text">{{ s.step }}</span>
      <span class="value-expected">预期：{{ s.expected }}</span>
    </li>
  </ol>
  <span v-else class="value-text">{{ text }}</span>
</template>

<style scoped>
.value-tags {
  display: inline-flex;
  flex-wrap: wrap;
  gap: 4px;
}

.value-steps {
  margin: 0;
  padding-left: 18px;
}

.value-steps li {
  margin: 2px 0;
  line-height: 1.5;
}

.value-step-text {
  display: block;
}

.value-expected {
  display: block;
  font-size: 12px;
  color: #86909c;
}

.value-text {
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
