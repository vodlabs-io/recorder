import { Subjects } from "@shared/daemon/subjects"
import type {
  ProtectionRule,
  RetentionApplyResult,
  RetentionForecast,
  RetentionHistoryPage,
  RetentionHistoryQuery,
  RetentionPolicy,
  RetentionPreview,
  RetentionStatus,
  VODMarkResult,
} from "@shared/types"

// One daemon request on a cleanup subject; each client supplies its own
// transport (the desktop's Bun proxy, or the Web UI's NATS session).
export type RetentionRequest = (subject: string, payload: unknown) => Promise<unknown>

// RetentionMethods are the DaemonClient's cleanup, favorites and protection
// calls, built once over a client's transport.
export type RetentionMethods = {
  getRetentionStatus(): Promise<RetentionStatus>
  // previewRetention plans a draft policy, or the current one, as the user
  // would confirm it.
  previewRetention(policy?: RetentionPolicy): Promise<RetentionPreview>
  // applyRetention saves a policy. When it deletes VODs now, planId must name
  // a preview of it; without one the preview comes back unsaved.
  applyRetention(policy: RetentionPolicy, planId?: string): Promise<RetentionApplyResult>
  runRetention(planId?: string, resume?: boolean): Promise<string>
  getRetentionForecast(days?: number): Promise<RetentionForecast[]>
  getRetentionHistory(q?: RetentionHistoryQuery): Promise<RetentionHistoryPage>
  getProtectionRules(): Promise<ProtectionRule[]>
  setProtectionRule(rule: {
    scope: "platform" | "streamer"
    platform: string
    username?: string
    protected: boolean
  }): Promise<ProtectionRule[]>
  markVODs(
    dirs: string[],
    marks: { favorite?: boolean; protected?: boolean },
  ): Promise<VODMarkResult[]>
}

export function retentionMethods(request: RetentionRequest): RetentionMethods {
  return {
    getRetentionStatus: () => request(Subjects.retentionStatus, {}) as Promise<RetentionStatus>,
    previewRetention: (policy) =>
      request(Subjects.retentionPreview, policy ? { policy } : {}) as Promise<RetentionPreview>,
    applyRetention: (policy, planId) =>
      request(Subjects.retentionApply, { policy, plan_id: planId }) as Promise<RetentionApplyResult>,
    runRetention: (planId, resume) =>
      request(Subjects.retentionRun, { plan_id: planId, resume }) as Promise<string>,
    getRetentionForecast: (days) =>
      request(Subjects.retentionForecast, { days }) as Promise<RetentionForecast[]>,
    getRetentionHistory: (q) =>
      request(Subjects.retentionHistory, q ?? {}) as Promise<RetentionHistoryPage>,
    getProtectionRules: () => request(Subjects.retentionRules, {}) as Promise<ProtectionRule[]>,
    setProtectionRule: (rule) =>
      request(Subjects.retentionProtect, rule) as Promise<ProtectionRule[]>,
    markVODs: async (dirs, marks) => {
      const res = (await request(Subjects.vodsMark, { dirs, ...marks })) as {
        results: VODMarkResult[]
      }
      return res.results
    },
  }
}
