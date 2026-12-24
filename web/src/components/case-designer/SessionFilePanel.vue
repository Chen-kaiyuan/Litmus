<script setup lang="ts">
import { computed, ref } from 'vue'

import { downloadSessionFile, uploadSessionFile } from '@/api/caseDesigner'
import type { SessionFile } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'

const props = withDefaults(defineProps<{
  sessionId: string
  files: SessionFile[]
  canWrite?: boolean
}>(), {
  canWrite: true,
})

const emit = defineEmits<{
  uploaded: [file: SessionFile]
}>()

const MAX_FILE_SIZE = 10 * 1024 * 1024
const ALLOWED_EXTENSIONS = ['png', 'jpg', 'jpeg', 'webp', 'gif', 'txt', 'log', 'json']

const selectedFile = ref<File | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const uploading = ref(false)
const downloading = ref<string[]>([])
const uploadError = ref('')
const downloadError = ref('')

const uploadFiles = computed(() => props.files.filter((file) => file.kind === 'upload'))
const artifactFiles = computed(() => props.files.filter((file) => file.kind === 'artifact'))
const contextFiles = computed(() => props.files.filter((file) => file.kind === 'context'))

function chooseFile(event: Event): void {
  selectedFile.value = (event.target as HTMLInputElement).files?.[0] ?? null
  uploadError.value = ''
}

function validate(file: File): string {
  const extension = file.name.toLowerCase().split('.').pop() ?? ''
  if (!ALLOWED_EXTENSIONS.includes(extension)) {
    return `文件扩展名不受支持；可用 ${ALLOWED_EXTENSIONS.join('/')}，最终以服务端校验为准`
  }
  if (file.size > MAX_FILE_SIZE) return '文件超过 10MiB，请缩小后再上传；最终以服务端校验为准'
  return ''
}

async function upload(): Promise<void> {
  if (!props.canWrite || uploading.value) return
  uploadError.value = ''
  if (!selectedFile.value) {
    uploadError.value = '请选择要上传的文件'
    return
  }
  uploadError.value = validate(selectedFile.value)
  if (uploadError.value) return
  uploading.value = true
  try {
    const uploaded = await uploadSessionFile(props.sessionId, selectedFile.value)
    emit('uploaded', uploaded)
    selectedFile.value = null
    if (fileInput.value) fileInput.value.value = ''
  } catch (err) {
    uploadError.value = errorMessage(err)
  } finally {
    uploading.value = false
  }
}

async function download(file: SessionFile): Promise<void> {
  if (downloading.value.includes(file.id)) return
  downloadError.value = ''
  downloading.value.push(file.id)
  try {
    const blob = await downloadSessionFile(file.id)
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.file_name
    document.body.appendChild(anchor)
    anchor.click()
    anchor.remove()
    URL.revokeObjectURL(url)
  } catch (err) {
    downloadError.value = errorMessage(err)
  } finally {
    downloading.value = downloading.value.filter((id) => id !== file.id)
  }
}
</script>

<template>
  <section class="session-file-panel" aria-label="Session 文件与产物">
    <h2>Session 文件与产物</h2>
    <p class="upload-hint">最大 10MiB；扩展名 png/jpg/jpeg/webp/gif/txt/log/json。大小、扩展名与实际 MIME 最终以服务端校验为准。</p>
    <label>
      <span>选择 Session 文件</span>
      <input
        ref="fileInput"
        type="file"
        accept=".png,.jpg,.jpeg,.webp,.gif,.txt,.log,.json"
        :disabled="!canWrite || uploading"
        @change="chooseFile"
      >
    </label>
    <button type="button" :disabled="!canWrite || uploading" @click="upload">
      {{ uploading ? '正在上传' : '上传文件' }}
    </button>
    <p v-if="uploadError" class="upload-error" role="alert">{{ uploadError }}</p>
    <p v-if="downloadError" role="alert">{{ downloadError }}</p>

    <section class="file-group">
      <h3>上传文件（upload）</h3>
      <article v-for="file in uploadFiles" :key="file.id" class="session-file session-file--upload">
        <span>{{ file.file_name }}</span>
        <span>{{ file.size }} 字节</span>
        <button
          type="button"
          :aria-label="`下载 ${file.file_name}`"
          :disabled="downloading.includes(file.id)"
          @click="download(file)"
        >下载</button>
      </article>
      <p v-if="uploadFiles.length === 0" class="empty">暂无上传文件</p>
    </section>

    <section class="file-group">
      <h3>运行产物（artifact）</h3>
      <article v-for="file in artifactFiles" :key="file.id" class="session-file session-file--artifact">
        <span>{{ file.file_name }}</span>
        <span>Run {{ file.run_id }}</span>
        <span>{{ file.size }} 字节</span>
        <button
          type="button"
          :aria-label="`下载 ${file.file_name}`"
          :disabled="downloading.includes(file.id)"
          @click="download(file)"
        >下载</button>
      </article>
      <p v-if="artifactFiles.length === 0" class="empty">暂无运行产物</p>
    </section>

    <section v-if="contextFiles.length" class="file-group">
      <h3>上下文快照（context）</h3>
      <article v-for="file in contextFiles" :key="file.id" class="session-file session-file--context">
        <span>{{ file.file_name }}</span>
        <button
          type="button"
          :aria-label="`下载 ${file.file_name}`"
          :disabled="downloading.includes(file.id)"
          @click="download(file)"
        >下载</button>
      </article>
    </section>
  </section>
</template>

<style scoped>
.session-file-panel,
.file-group {
  display: grid;
  gap: 10px;
}

.session-file-panel {
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.session-file-panel h2,
.session-file-panel h3,
.session-file-panel p {
  margin: 0;
}

.session-file-panel label {
  display: grid;
  gap: 6px;
}

.session-file {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  padding: 8px;
  border-radius: 4px;
  background: var(--el-fill-color-light);
}

.session-file--artifact {
  border-left: 3px solid var(--el-color-success);
}

.upload-hint,
.empty {
  color: var(--el-text-color-secondary);
}

.upload-error {
  color: var(--el-color-danger);
}
</style>
