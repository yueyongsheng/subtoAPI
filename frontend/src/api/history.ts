import { apiClient } from './client'

export interface HistoryKey {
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
  issue?: string
}
export interface HistoryPolicy {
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
  prompt?: string
  answer?: string
  at: string
  expires: string
  model: string
  status: string
  ungrouped: boolean
  turns: number
  requests: number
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
}
export const historyApi = {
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
  async search(params: HistoryFilter, signal?: AbortSignal) {
    return (await apiClient.post<HistoryPage>('/history/search', params, { signal })).data
  },
  async rename(key: number, thread: string, title: string) {
    await apiClient.put(`/history/${key}/${thread}`, { title })
  },
  async remove(key: number, thread: string) {
    await apiClient.delete(`/history/${key}/${thread}`)
  },
  async policy(id: number) {
    return (await apiClient.get<HistoryPolicy>(`/admin/history/${id}`)).data
  },
  async configure(p: HistoryPolicy) {
    const { user_id, enabled, revision, quota_mib, warn_percent } = p
    const keys = p.keys.map(({ id, allowed, viewer_id, quota_mib, retention_days }) => ({
      id,
      allowed,
      viewer_id: viewer_id || 0,
      quota_mib,
      retention_days
    }))
    return (
      await apiClient.put<HistoryPolicy>(`/admin/history/${user_id}`, {
        user_id,
        enabled,
        revision,
        quota_mib,
        warn_percent,
        keys
      })
    ).data
  }
}
