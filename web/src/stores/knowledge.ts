import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import {
  createKnowledgeNode,
  deleteKnowledgeNode,
  listKnowledgeDocs,
  listKnowledgeNodes,
  updateKnowledgeNode,
} from '@/api/litmus'
import type { KnowledgeDocSummary, KnowledgeNodeInfo } from '@/api/types'

export interface KnowledgeTreeNode {
  id: string
  name: string
  children: KnowledgeTreeNode[]
}

// 知识库页的目录树 / 文档列表（文档编辑表单态留在组件内，不入全局 store；
// 树语义与模块树一致：平铺接口组树，parent_id 为准）
export const useKnowledgeStore = defineStore('knowledge', () => {
  const projectId = ref('')

  // ---- 目录树 ----
  const nodes = ref<KnowledgeNodeInfo[]>([])
  const nodesLoading = ref(false)
  const selectedNodeId = ref<string | null>(null) // null = 全部文档

  // ---- 文档列表 ----
  const docs = ref<KnowledgeDocSummary[]>([])
  const docsLoading = ref(false)

  const nodeTree = computed<KnowledgeTreeNode[]>(() => {
    const map = new Map<string, KnowledgeTreeNode>()
    const roots: KnowledgeTreeNode[] = []
    for (const n of nodes.value) map.set(n.id, { id: n.id, name: n.name, children: [] })
    for (const n of nodes.value) {
      const node = map.get(n.id)
      if (!node) continue
      const parent = n.parent_id ? map.get(n.parent_id) : undefined
      if (parent) parent.children.push(node)
      else roots.push(node)
    }
    return roots
  })

  const nodeMap = computed<Record<string, KnowledgeNodeInfo>>(() =>
    Object.fromEntries(nodes.value.map((n) => [n.id, n])),
  )

  function nodeName(id: string | null | undefined): string {
    if (!id) return ''
    return nodeMap.value[id]?.name ?? id
  }

  async function init(pid: string): Promise<void> {
    projectId.value = pid
    selectedNodeId.value = null
    docs.value = []
    await fetchNodes()
    await fetchDocs()
  }

  async function fetchNodes(): Promise<void> {
    if (!projectId.value) return
    nodesLoading.value = true
    try {
      nodes.value = await listKnowledgeNodes(projectId.value)
    } finally {
      nodesLoading.value = false
    }
  }

  async function fetchDocs(): Promise<void> {
    if (!projectId.value) return
    docsLoading.value = true
    try {
      docs.value = await listKnowledgeDocs(projectId.value, {
        node_id: selectedNodeId.value ?? undefined,
      })
    } finally {
      docsLoading.value = false
    }
  }

  function selectNode(nodeId: string | null): Promise<void> {
    if (selectedNodeId.value === nodeId) return Promise.resolve()
    selectedNodeId.value = nodeId
    return fetchDocs()
  }

  async function addNode(name: string, parentId: string | null): Promise<void> {
    await createKnowledgeNode(
      projectId.value,
      parentId ? { name, parent_id: parentId } : { name },
    )
    await fetchNodes()
  }

  async function renameNode(nodeId: string, name: string): Promise<void> {
    await updateKnowledgeNode(nodeId, { name })
    await fetchNodes()
  }

  /** parentId 传 null = 显式移回根级（请求体 parent_id: null） */
  async function moveNode(nodeId: string, parentId: string | null): Promise<void> {
    await updateKnowledgeNode(nodeId, { parent_id: parentId })
    await fetchNodes()
  }

  async function removeNode(nodeId: string): Promise<void> {
    await deleteKnowledgeNode(nodeId)
    await fetchNodes()
    if (selectedNodeId.value === nodeId) {
      selectedNodeId.value = null
    }
    await fetchDocs()
  }

  return {
    projectId,
    nodes,
    nodesLoading,
    selectedNodeId,
    docs,
    docsLoading,
    nodeTree,
    nodeMap,
    nodeName,
    init,
    fetchNodes,
    fetchDocs,
    selectNode,
    addNode,
    renameNode,
    moveNode,
    removeNode,
  }
})
