<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { errorMessage } from '@/api/litmus'
import type { KnowledgeNodeInfo } from '@/api/types'
import { useKnowledgeStore, type KnowledgeTreeNode } from '@/stores/knowledge'
import { useProjectsStore } from '@/stores/projects'

// 知识库目录树：平铺接口组树；节点操作（新建子目录/重命名/移动/删除）+ 「全部文档」伪根节点。
// 树语义与模块树一致（同父重名 409、移入后代 400、非空拒删 409 提示透出）。
const { t } = useI18n()
const knowledgeStore = useKnowledgeStore()
const projectsStore = useProjectsStore()

type DialogMode = 'create-root' | 'create-child' | 'rename' | 'move'

interface TreeData {
  key: string
  // el-tree-select 默认按 value 取节点值（移动弹窗），el-tree 主树按 node-key="key" 取值，两者共存
  value?: string
  label: string
  isAll?: boolean
  children?: TreeData[]
}

const ALL_KEY = '__all__'
const ROOT_KEY = '__root__'

const treeData = computed<TreeData[]>(() => {
  const build = (nodes: KnowledgeTreeNode[]): TreeData[] =>
    nodes.map((n) => ({ key: n.id, label: n.name, children: build(n.children) }))
  return [{ key: ALL_KEY, label: t('knowledge.tree.allDocs'), isAll: true, children: build(knowledgeStore.nodeTree) }]
})

const selectedKey = computed(() => knowledgeStore.selectedNodeId ?? ALL_KEY)

function onNodeClick(data: TreeData): void {
  void knowledgeStore.selectNode(data.isAll ? null : data.key)
}

// ---- 节点操作 ----
const dialogVisible = ref(false)
const dialogMode = ref<DialogMode>('create-root')
const targetNode = ref<KnowledgeNodeInfo | null>(null)
const nameInput = ref('')
const moveParentId = ref<string | null>(null)
const submitting = ref(false)

const dialogTitle = computed(() => {
  switch (dialogMode.value) {
    case 'create-root':
      return t('knowledge.tree.createRootTitle')
    case 'create-child':
      return t('knowledge.tree.createChildTitle', { name: targetNode.value?.name ?? '' })
    case 'rename':
      return t('knowledge.tree.renameTitle', { name: targetNode.value?.name ?? '' })
    default:
      return t('knowledge.tree.moveTitle', { name: targetNode.value?.name ?? '' })
  }
})

/** 移动目标：首项为「根级」伪节点（移回根级），其余排除自身与后代（移入后代会成环，后端 400） */
const moveTreeData = computed<TreeData[]>(() => {
  const excluded = new Set<string>()
  const walk = (id: string) => {
    excluded.add(id)
    for (const n of knowledgeStore.nodes) {
      if (n.parent_id === id) walk(n.id)
    }
  }
  if (targetNode.value) walk(targetNode.value.id)
  const build = (nodes: KnowledgeTreeNode[]): TreeData[] => {
    const result: TreeData[] = []
    for (const n of nodes) {
      if (excluded.has(n.id)) continue
      const children = build(n.children)
      result.push({ key: n.id, value: n.id, label: n.name, children: children.length > 0 ? children : undefined })
    }
    return result
  }
  return [{ key: ROOT_KEY, value: ROOT_KEY, label: t('knowledge.tree.rootOption'), children: build(knowledgeStore.nodeTree) }]
})

function openCreateRoot(): void {
  dialogMode.value = 'create-root'
  targetNode.value = null
  nameInput.value = ''
  dialogVisible.value = true
}

function openCreateChild(node: KnowledgeNodeInfo): void {
  dialogMode.value = 'create-child'
  targetNode.value = node
  nameInput.value = ''
  dialogVisible.value = true
}

function openRename(node: KnowledgeNodeInfo): void {
  dialogMode.value = 'rename'
  targetNode.value = node
  nameInput.value = node.name
  dialogVisible.value = true
}

function openMove(node: KnowledgeNodeInfo): void {
  dialogMode.value = 'move'
  targetNode.value = node
  moveParentId.value = null
  dialogVisible.value = true
}

function onNodeCommand(command: string, node: KnowledgeNodeInfo): void {
  if (command === 'create-child') openCreateChild(node)
  else if (command === 'rename') openRename(node)
  else if (command === 'move') openMove(node)
  else if (command === 'delete') onDelete(node)
}

async function submitDialog(): Promise<void> {
  if (submitting.value) return
  const name = nameInput.value.trim()
  if (dialogMode.value !== 'move' && !name) {
    ElMessage.warning(t('knowledge.tree.nameRequired'))
    return
  }
  if (dialogMode.value === 'move' && !moveParentId.value) {
    ElMessage.warning(t('knowledge.tree.parentRequired'))
    return
  }
  submitting.value = true
  try {
    switch (dialogMode.value) {
      case 'create-root':
        await knowledgeStore.addNode(name, null)
        ElMessage.success(t('knowledge.tree.nodeCreated'))
        break
      case 'create-child':
        await knowledgeStore.addNode(name, targetNode.value!.id)
        ElMessage.success(t('knowledge.tree.nodeCreated'))
        break
      case 'rename':
        await knowledgeStore.renameNode(targetNode.value!.id, name)
        ElMessage.success(t('knowledge.tree.nodeRenamed'))
        break
      case 'move': {
        const target = moveParentId.value
        await knowledgeStore.moveNode(targetNode.value!.id, target === ROOT_KEY ? null : target)
        ElMessage.success(t('knowledge.tree.nodeMoved'))
        break
      }
    }
    dialogVisible.value = false
  } catch (err) {
    // 同级重名 409 / 环 400 等直接透出后端提示
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

function onDelete(node: KnowledgeNodeInfo): void {
  ElMessageBox.confirm(t('knowledge.tree.deleteConfirm', { name: node.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await knowledgeStore.removeNode(node.id)
        ElMessage.success(t('knowledge.tree.nodeDeleted'))
      } catch (err) {
        // 非空目录（有子目录或直挂文档）后端 409 拒绝，提示透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="node-panel" v-loading="knowledgeStore.nodesLoading">
    <div class="node-head">
      <span class="node-title">{{ t('knowledge.tree.title') }}</span>
      <el-button
        size="small"
        text
        type="primary"
        :disabled="!projectsStore.canWriteKnowledge"
        @click="openCreateRoot"
      >
        {{ t('knowledge.tree.createRoot') }}
      </el-button>
    </div>
    <el-tree
      :data="treeData"
      node-key="key"
      :current-node-key="selectedKey"
      highlight-current
      default-expand-all
      :expand-on-click-node="false"
      @node-click="(data: TreeData) => onNodeClick(data)"
    >
      <template #default="{ data }">
        <span class="tree-node">
          <span class="tree-label">{{ data.label }}</span>
          <el-dropdown
            v-if="!data.isAll && projectsStore.canWriteKnowledge"
            trigger="click"
            @command="(command: string) => onNodeCommand(command, knowledgeStore.nodeMap[data.key]!)"
          >
            <el-button size="small" text class="node-more" @click.stop>⋯</el-button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item command="create-child">{{ t('knowledge.tree.createChild') }}</el-dropdown-item>
                <el-dropdown-item command="rename">{{ t('knowledge.tree.rename') }}</el-dropdown-item>
                <el-dropdown-item command="move">{{ t('knowledge.tree.move') }}</el-dropdown-item>
                <el-dropdown-item command="delete" divided>{{ t('knowledge.tree.delete') }}</el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </span>
      </template>
    </el-tree>

    <el-dialog v-model="dialogVisible" :title="dialogTitle" width="420px" :close-on-click-modal="false">
      <el-form label-width="88px" v-if="dialogMode !== 'move'">
        <el-form-item :label="t('knowledge.tree.nameLabel')" required>
          <el-input v-model="nameInput" maxlength="128" @keyup.enter="submitDialog" />
        </el-form-item>
      </el-form>
      <el-form v-else label-width="88px">
        <el-form-item :label="t('knowledge.tree.parentLabel')" required>
          <el-tree-select
            v-model="moveParentId"
            :data="moveTreeData"
            check-strictly
            :placeholder="t('knowledge.tree.parentPlaceholder')"
            style="width: 100%"
          />
          <div class="field-hint">{{ t('knowledge.tree.moveHint') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="submitting" @click="submitDialog">{{ t('common.confirm') }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.node-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 300px;
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.node-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.node-title {
  font-size: 13px;
  font-weight: 600;
}

.tree-node {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: space-between;
  min-width: 0;
}

.tree-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-more {
  padding: 2px 4px;
  color: #86909c;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
