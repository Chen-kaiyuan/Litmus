<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { errorMessage } from '@/api/litmus'
import type { ModuleInfo } from '@/api/types'
import { useCasesStore, type ModuleTreeNode } from '@/stores/cases'
import { useProjectsStore } from '@/stores/projects'

// 模块树：平铺接口组树；节点操作（新建子模块/重命名/移动/删除）+ 「全部用例」伪根节点
const { t } = useI18n()
const casesStore = useCasesStore()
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
  const build = (nodes: ModuleTreeNode[]): TreeData[] =>
    nodes.map((n) => ({ key: n.id, label: n.name, children: build(n.children) }))
  return [{ key: ALL_KEY, label: t('cases.tree.allCases'), isAll: true, children: build(casesStore.moduleTree) }]
})

const selectedKey = computed(() => casesStore.selectedModuleId ?? ALL_KEY)

function onNodeClick(data: TreeData): void {
  void casesStore.selectModule(data.isAll ? null : data.key)
}

// ---- 节点操作 ----
const dialogVisible = ref(false)
const dialogMode = ref<DialogMode>('create-root')
const targetModule = ref<ModuleInfo | null>(null)
const nameInput = ref('')
const moveParentId = ref<string | null>(null)
const submitting = ref(false)

const dialogTitle = computed(() => {
  switch (dialogMode.value) {
    case 'create-root':
      return t('cases.tree.createRootTitle')
    case 'create-child':
      return t('cases.tree.createChildTitle', { name: targetModule.value?.name ?? '' })
    case 'rename':
      return t('cases.tree.renameTitle', { name: targetModule.value?.name ?? '' })
    default:
      return t('cases.tree.moveTitle', { name: targetModule.value?.name ?? '' })
  }
})

/** 移动目标：首项为「根级」伪节点（移回根级），其余排除自身与后代（移入后代会成环，后端 400） */
const moveTreeData = computed<TreeData[]>(() => {
  const excluded = new Set<string>()
  const walk = (id: string) => {
    excluded.add(id)
    for (const m of casesStore.modules) {
      if (m.parent_id === id) walk(m.id)
    }
  }
  if (targetModule.value) walk(targetModule.value.id)
  const build = (nodes: ModuleTreeNode[]): TreeData[] => {
    const result: TreeData[] = []
    for (const n of nodes) {
      if (excluded.has(n.id)) continue
      const children = build(n.children)
      result.push({ key: n.id, value: n.id, label: n.name, children: children.length > 0 ? children : undefined })
    }
    return result
  }
  return [{ key: ROOT_KEY, value: ROOT_KEY, label: t('cases.tree.rootOption'), children: build(casesStore.moduleTree) }]
})

function openCreateRoot(): void {
  dialogMode.value = 'create-root'
  targetModule.value = null
  nameInput.value = ''
  dialogVisible.value = true
}

function openCreateChild(module: ModuleInfo): void {
  dialogMode.value = 'create-child'
  targetModule.value = module
  nameInput.value = ''
  dialogVisible.value = true
}

function openRename(module: ModuleInfo): void {
  dialogMode.value = 'rename'
  targetModule.value = module
  nameInput.value = module.name
  dialogVisible.value = true
}

function openMove(module: ModuleInfo): void {
  dialogMode.value = 'move'
  targetModule.value = module
  moveParentId.value = null
  dialogVisible.value = true
}

function onNodeCommand(command: string, module: ModuleInfo): void {
  if (command === 'create-child') openCreateChild(module)
  else if (command === 'rename') openRename(module)
  else if (command === 'move') openMove(module)
  else if (command === 'delete') onDelete(module)
}

async function submitDialog(): Promise<void> {
  if (submitting.value) return
  const name = nameInput.value.trim()
  if (dialogMode.value !== 'move' && !name) {
    ElMessage.warning(t('cases.tree.nameRequired'))
    return
  }
  if (dialogMode.value === 'move' && !moveParentId.value) {
    ElMessage.warning(t('cases.tree.parentRequired'))
    return
  }
  submitting.value = true
  try {
    switch (dialogMode.value) {
      case 'create-root':
        await casesStore.addModule(name, null)
        ElMessage.success(t('cases.tree.moduleCreated'))
        break
      case 'create-child':
        await casesStore.addModule(name, targetModule.value!.id)
        ElMessage.success(t('cases.tree.moduleCreated'))
        break
      case 'rename':
        await casesStore.renameModule(targetModule.value!.id, name)
        ElMessage.success(t('cases.tree.moduleRenamed'))
        break
      case 'move': {
        const target = moveParentId.value
        await casesStore.moveModule(targetModule.value!.id, target === ROOT_KEY ? null : target)
        ElMessage.success(t('cases.tree.moduleMoved'))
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

function onDelete(module: ModuleInfo): void {
  ElMessageBox.confirm(t('cases.tree.deleteConfirm', { name: module.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await casesStore.removeModule(module.id)
        ElMessage.success(t('cases.tree.moduleDeleted'))
      } catch (err) {
        // 非空模块（含子模块或直挂用例）后端 409 拒绝，提示透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="module-panel" v-loading="casesStore.modulesLoading">
    <div class="module-head">
      <span class="module-title">{{ t('cases.tree.title') }}</span>
      <el-button
        size="small"
        text
        type="primary"
        :disabled="!projectsStore.canWriteCases"
        @click="openCreateRoot"
      >
        {{ t('cases.tree.createRoot') }}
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
            v-if="!data.isAll && projectsStore.canWriteCases"
            trigger="click"
            @command="(command: string) => onNodeCommand(command, casesStore.moduleMap[data.key]!)"
          >
            <el-button size="small" text class="node-more" @click.stop>⋯</el-button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item command="create-child">{{ t('cases.tree.createChild') }}</el-dropdown-item>
                <el-dropdown-item command="rename">{{ t('cases.tree.rename') }}</el-dropdown-item>
                <el-dropdown-item command="move">{{ t('cases.tree.move') }}</el-dropdown-item>
                <el-dropdown-item command="delete" divided>{{ t('cases.tree.delete') }}</el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </span>
      </template>
    </el-tree>

    <el-dialog v-model="dialogVisible" :title="dialogTitle" width="420px" :close-on-click-modal="false">
      <el-form label-width="88px" v-if="dialogMode !== 'move'">
        <el-form-item :label="t('cases.tree.nameLabel')" required>
          <el-input v-model="nameInput" maxlength="128" @keyup.enter="submitDialog" />
        </el-form-item>
      </el-form>
      <el-form v-else label-width="88px">
        <el-form-item :label="t('cases.tree.parentLabel')" required>
          <el-tree-select
            v-model="moveParentId"
            :data="moveTreeData"
            check-strictly
            :placeholder="t('cases.tree.parentPlaceholder')"
            style="width: 100%"
          />
          <div class="field-hint">{{ t('cases.tree.moveHint') }}</div>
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
.module-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 300px;
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.module-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.module-title {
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
