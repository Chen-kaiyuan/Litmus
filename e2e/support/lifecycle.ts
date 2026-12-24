export interface TestGate {
  readonly passed: Promise<void>
  release(): void
}

export function createTestGate(): TestGate {
  let release!: () => void
  const passed = new Promise<void>((resolve) => { release = resolve })
  return { passed, release }
}

export interface CaseDesignerLifecycleGates {
  planExecuted: TestGate
  caseExecuted: Record<string, TestGate>
  revisionWaitingApproval: TestGate
  dryRunSucceeded: TestGate
}

export function createLifecycleGates(): CaseDesignerLifecycleGates {
  return {
    planExecuted: createTestGate(),
    caseExecuted: {
      1: createTestGate(),
      2: createTestGate(),
    },
    revisionWaitingApproval: createTestGate(),
    dryRunSucceeded: createTestGate(),
  }
}
