import { apiClient } from './client'

export interface HistoryDiagnostic {
  reason?: string
  at?: string
  child_at?: string
}
export interface HistoryKey {
  diagnostic?: HistoryDiagnostic
  id: number
  name: string
  owner: boolean
  allowed: boolean
  recording: boolean
  viewer_id: number
  quota_mib: number
  used_bytes: number
  retention_days: number
  generation: number
  consented_at?: string
  authorized_start?: boolean
  authorized_resume?: boolean
  admin_started?: boolean
  retired?: boolean
  issue?: string
}
export interface HistoryPolicy {
  summary_enabled?: boolean
  user_id: number
  revision: number
  enabled: boolean
  quota_mib: number
  warn_percent: number
  used_bytes: number
  keys: HistoryKey[]
  guard: string
  disk_percent?: number
  dropped?: number
  failures?: number
  queued_bytes?: number
}
export interface HistoryFilter {
  key_id: number
  from: string
  to: string
  from_time?: string
  to_time?: string
  model: string
  keyword: string
  thread?: string
  page: number
}
export interface HistoryItem {
  id: number
  thread: string
  title: string
  missing_prompt?: boolean
  prompt?: string
  answer?: string
  at: string
  expires: string
  model: string
  status: string
  ungrouped: boolean
  turns: number
  requests: number
  open_turns?: number
  pending: number
  cost: number
}
export interface HistoryPage {
  items: HistoryItem[]
  total: number
  turns: number
  requests: number
  cost: number
  other_cost?: number
  unlinked_requests?: number
  before_recording_requests?: number
  last_request_at?: string
  diagnostic?: HistoryDiagnostic
}
export interface ThreadSummary {
  thread: string
  at: string
  last_id: number
  turns: number
}
export interface ThreadPage {
  items: ThreadSummary[]
  more: boolean
}
export type BulkTarget =
  | { scope: 'account' }
  | { scope: 'keys'; key_ids: number[] }
  | {
      scope: 'threads'
      key_ids: [number]
      threads: Pick<ThreadSummary, 'thread' | 'last_id' | 'turns'>[]
    }
export interface BulkReview {
  keys: number
  threads: number
  turns: number
  reports: number
  token?: string
}
export const historyApi = {
  async bulkPreview(user: number, target: BulkTarget) {
    return (await apiClient.post<BulkReview>(`/admin/history/${user}/bulk-preview`, target)).data
  },
  async bulkDelete(user: number, target: BulkTarget, token: string) {
    return (
      await apiClient.post<BulkReview>(`/admin/history/${user}/bulk-delete`, {
        ...target,
        confirm: true,
        token,
        ...(target.scope === 'account' ? { confirm_user_id: user } : {})
      })
    ).data
  },
  async settings() {
    return (await apiClient.get<HistoryPolicy>('/history/settings')).data
  },
  async toggle(key: HistoryKey, consent: boolean) {
    return (
      await apiClient.put<HistoryPolicy>('/history/recording', {
        key_id: key.id,
        generation: key.generation,
        recording: !key.recording,
        consent
      })
    ).data
  },
  async models(
    { key_id, from, to, from_time, to_time }: Pick<HistoryFilter, 'key_id' | 'from' | 'to' | 'from_time' | 'to_time'>,
    signal?: AbortSignal
  ) {
    const { data } = await apiClient.post<{ models?: string[] }>(
      '/history/search',
      { key_id, from, to, from_time, to_time, page: 1, models_only: true },
      { signal }
    )
    return data.models ?? []
  },
  async search(params: HistoryFilter, signal?: AbortSignal) {
    return (await apiClient.post<HistoryPage>('/history/search', params, { signal })).data
  },
  async rename(key: number, thread: string, title: string) {
    await apiClient.put(`/history/${key}/${thread}`, { title })
  },
  async adminThreads(user: number, key: number, page: number) {
    return (
      await apiClient.get<ThreadPage>(`/admin/history/${user}/keys/${key}/threads`, {
        params: { page }
      })
    ).data
  },
  async adminDelete(user: number, key: number, item: ThreadSummary) {
    const { thread, last_id, turns } = item
    await apiClient.delete(`/admin/history/${user}/keys/${key}/threads/${thread}`, {
      data: { last_id, turns, confirm: true }
    })
  },
  async policy(id: number) {
    return (await apiClient.get<HistoryPolicy>(`/admin/history/${id}`)).data
  },
  async configure(p: HistoryPolicy) {
    const { user_id, enabled, revision, quota_mib, warn_percent } = p
    const keys = p.keys
      .filter((k) => !k.retired)
      .map(
        ({
          id,
          allowed,
          viewer_id,
          quota_mib,
          retention_days,
          generation,
          authorized_start,
          authorized_resume,
          consented_at,
          recording
        }) => ({
          generation,
          authorized_start: !!(
            enabled &&
            allowed &&
            !recording &&
            !consented_at &&
            authorized_start
          ),
          authorized_resume: !!(
            enabled &&
            allowed &&
            !recording &&
            consented_at &&
            generation > 0 &&
            !authorized_start &&
            authorized_resume
          ),
          id,
          allowed,
          viewer_id: viewer_id || 0,
          quota_mib,
          retention_days
        })
      )
    return (
      await apiClient.put<HistoryPolicy>(`/admin/history/${user_id}`, {
        user_id,
        enabled,
        summary_enabled: enabled && !!p.summary_enabled,
        revision,
        quota_mib,
        warn_percent,
        keys
      })
    ).data
  }
}
