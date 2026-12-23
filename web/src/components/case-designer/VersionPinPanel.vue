<script setup lang="ts">
import type { AgentSession, AgentVersion } from '@/api/caseDesigner'

withDefaults(defineProps<{
  version?: AgentVersion | null
  envSnapshot?: AgentSession['env_snapshot']
  envSnapshotSha256?: string | null
}>(), {
  version: null,
  envSnapshot: () => [],
  envSnapshotSha256: null,
})
</script>

<template>
  <section class="version-pin-panel">
    <template v-if="version">
      <div class="pin-heading">
        <strong>不可变版本 v{{ version.version }}</strong>
        <span>{{ version.id }}</span>
      </div>
      <dl class="model-snapshot">
        <div><dt>模型</dt><dd>{{ version.model_snapshot.display_name }}</dd></div>
        <div><dt>上游模型</dt><dd>{{ version.model_snapshot.model_id }}</dd></div>
        <div><dt>协议</dt><dd>{{ version.model_snapshot.api_format }}</dd></div>
        <div><dt>Base URL</dt><dd>{{ version.model_snapshot.base_url }}</dd></div>
        <div><dt>Temperature</dt><dd>{{ version.model_snapshot.temperature }}</dd></div>
        <div><dt>视觉能力</dt><dd>{{ version.model_snapshot.vision_enabled ? '是' : '否' }}</dd></div>
        <div><dt>最大步数</dt><dd>{{ version.max_steps }}</dd></div>
        <div><dt>输入 Token 预算</dt><dd>{{ version.max_input_tokens }}</dd></div>
        <div><dt>输出 Token 预算</dt><dd>{{ version.max_output_tokens }}</dd></div>
        <div><dt>审批超时</dt><dd>{{ version.approval_timeout_seconds }} 秒</dd></div>
      </dl>
      <pre class="system-prompt">{{ version.system_prompt }}</pre>
    </template>
    <p v-else class="muted">版本快照不可用</p>

    <section v-if="envSnapshotSha256 || envSnapshot.length" class="environment-snapshot">
      <strong>环境快照</strong>
      <div class="snapshot-sha">SHA-256：{{ envSnapshotSha256 || '无' }}</div>
      <ul v-if="envSnapshot.length">
        <li v-for="(entry, index) in envSnapshot" :key="`${entry.key}-${index}`">
          <span class="env-key">{{ entry.key }}</span>
          <span>{{ entry.is_sensitive ? '敏感' : '非敏感' }}</span>
          <span>{{ entry.remark }}</span>
        </li>
      </ul>
      <p v-else class="muted">无环境变量</p>
    </section>
  </section>
</template>

<style scoped>
.version-pin-panel {
  display: grid;
  gap: 12px;
  padding: 12px;
  font-size: 13px;
  background: var(--el-fill-color-light);
  border-radius: 6px;
}

.pin-heading {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  justify-content: space-between;
}

.model-snapshot {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 20px;
  margin: 0;
}

.model-snapshot div {
  display: grid;
  grid-template-columns: 110px minmax(0, 1fr);
  gap: 8px;
}

.model-snapshot dt {
  color: var(--el-text-color-secondary);
}

.model-snapshot dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.system-prompt {
  max-height: 180px;
  margin: 0;
  padding: 10px;
  overflow: auto;
  font: inherit;
  white-space: pre-wrap;
  background: var(--el-bg-color);
  border-radius: 4px;
}

.environment-snapshot ul {
  display: grid;
  gap: 6px;
  padding: 0;
  margin: 8px 0 0;
  list-style: none;
}

.environment-snapshot li {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
}

.env-key {
  font-family: monospace;
}

.snapshot-sha {
  overflow-wrap: anywhere;
}

.muted {
  margin: 0;
  color: var(--el-text-color-secondary);
}

@media (max-width: 700px) {
  .model-snapshot {
    grid-template-columns: 1fr;
  }
}
</style>
