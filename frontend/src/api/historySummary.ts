import { apiClient } from './client'
import type { HistoryFilter, HistoryItem } from './history'

export interface SummaryScope {
  keys: number[]
  filter: HistoryFilter
  billing_key: number
}
export interface SummaryProgress {
  stage: 'accepted' | 'analyzing' | 'merging' | 'saving' | 'ready'
  completed: number
  total: number
  since: string
  failure?: string
}
export interface SummaryReportInfo {
  progress?: SummaryProgress
  checked_at?: string
  id: string
  created: string
  expires: string
  model: string
  effort: string
  state: 'running' | 'ready' | 'failed'
  scope: SummaryScope
  threads: number
  turns: number
}
export interface SummaryPreview {
  token: string
  group: string
  threads: number
  turns: number
  skipped: number
  calls: number
  expires: string
  models: { id: string; efforts: string[] }[]
  counts: { key: number; threads: number; turns: number; skipped: number }[]
  existing: SummaryReportInfo[] | null
}
export interface SummaryWork {
  project: string
  title: string
  status: string
  detail: string
  sources: number[]
}
export interface SummaryReport extends SummaryReportInfo {
  source_keys?: number[]
  content?: {
    headline: string
    overview: string
    items: SummaryWork[]
    followups: { text: string; sources: number[] }[] | null
    tips: { text: string; sources: number[] }[] | null
  }
}
const base = '/history/summary'
export const summaryApi = {
  async preview(scope: SummaryScope, signal: AbortSignal) {
    return (await apiClient.post<SummaryPreview>(base + '/preview', scope, { signal, timeout: 115000 }))
      .data
  },
  async generate(scope: SummaryScope, model: string, effort: string, token: string, retry?: string) {
    return (
      await apiClient.post<SummaryReportInfo>(
        base + '/generate',
        { ...scope, model, effort, token, retry, consent: true },
        { timeout: 115000 }
      )
    ).data
  },
  async reports() {
    return (await apiClient.get<SummaryReportInfo[]>(base + '/reports')).data
  },
  async report(id: string, signal?: AbortSignal) {
    return (await apiClient.get<SummaryReport>(base + '/reports/' + id, { signal, timeout: 20000 })).data
  },
  async source(id: string, n: number) {
    return (await apiClient.get<HistoryItem>(base + '/reports/' + id + '/source/' + n)).data
  }
}
