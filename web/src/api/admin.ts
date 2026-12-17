import { request } from './http'
import type {
  AIModelInfo,
  CreateAIModelRequest,
  GenerationOptions,
  TestAIModelRequest,
  TestFigmaMCPRequest,
  UpdateAIModelRequest,
} from './types'

// ---- AI models / generation options（模型管理，仅全局管理员）----

export function listAIModels(): Promise<AIModelInfo[]> {
  return request<AIModelInfo[]>('GET', '/ai-models')
}

export function createAIModel(req: CreateAIModelRequest): Promise<AIModelInfo> {
  return request<AIModelInfo>('POST', '/ai-models', { body: req })
}

export function updateAIModel(modelId: string, req: UpdateAIModelRequest): Promise<AIModelInfo> {
  return request<AIModelInfo>('PATCH', `/ai-models/${modelId}`, { body: req })
}

export function deleteAIModel(modelId: string): Promise<void> {
  return request<void>('DELETE', `/ai-models/${modelId}`)
}

export function setDefaultAIModel(modelId: string): Promise<void> {
  return request<void>('POST', `/ai-models/${modelId}/default`)
}

export function testAIModelCandidate(req: TestAIModelRequest): Promise<void> {
  return request<void>('POST', '/ai-models/test', { body: req })
}

export function testSavedAIModel(modelId: string, req: TestAIModelRequest): Promise<void> {
  return request<void>('POST', `/ai-models/${modelId}/test`, { body: req })
}

export function getGenerationOptions(): Promise<GenerationOptions> {
  return request<GenerationOptions>('GET', '/generation-options')
}

// ---- Figma MCP（系统集成，仅全局管理员）----

export function testFigmaMCPConnection(req: TestFigmaMCPRequest = {}): Promise<void> {
  return request<void>('POST', '/integrations/figma_mcp/test', { body: req })
}
