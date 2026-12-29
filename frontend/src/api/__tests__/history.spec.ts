import { describe, expect, it, vi } from 'vitest'
import { historyApi, type HistoryPolicy } from '../history'
const client = vi.hoisted(() => ({ post: vi.fn(), put: vi.fn(), delete: vi.fn() }))
vi.mock('../client', () => ({ apiClient: client }))

describe('History policy transport', () => {
  it('requests model names with the key and time window only', async () => {
    const { signal } = new AbortController()
    const draft = {
      key_id: 11, from: '2026-12-21', to: '2026-12-27', from_time: '09:00', to_time: '17:59',
      keyword: 'draft text', model: 'previous', thread: 'example', page: 4
    }
    client.post.mockResolvedValueOnce({ data: { models: ['alpha', 'beta'] } })
    expect(await historyApi.models(draft, signal)).toEqual(['alpha', 'beta'])
    expect(client.post).toHaveBeenCalledWith('/history/search', {
      key_id: 11, from: '2026-12-21', to: '2026-12-27', from_time: '09:00', to_time: '17:59',
      page: 1, models_only: true
    }, { signal })
    client.post.mockResolvedValueOnce({ data: { items: [] } })
    expect(await historyApi.models(draft, signal)).toEqual([])
  })

  it('only sends explicit starts on eligible keys and skips retired credentials', async () => {
    client.put.mockResolvedValueOnce({ data: {} })
    const key = {
      id: 11,
      name: 'private',
      allowed: true,
      viewer_id: 0,
      quota_mib: 512,
      used_bytes: 0,
      retention_days: 7,
      owner: true,
      recording: false,
      generation: 1,
      authorized_start: true
    }
    const p: HistoryPolicy = {
      user_id: 1,
      enabled: true,
      revision: 1,
      quota_mib: 1024,
      warn_percent: 70,
      used_bytes: 0,
      guard: '',
      keys: [
        key,
        { ...key, id: 12, recording: true },
        { ...key, id: 13, consented_at: 'previous' },
        { ...key, id: 14, allowed: false },
        { ...key, id: 15, retired: true },
        { ...key, id: 16, authorized_start: false },
        { ...key, id: 17, authorized_start: false, authorized_resume: true, consented_at: 'past' },
        { ...key, id: 18, authorized_start: false, authorized_resume: true },
        { ...key, id: 19, authorized_start: false, authorized_resume: true, consented_at: 'past', recording: true }
      ]
    }
    await historyApi.configure(p)
    const [url, body] = client.put.mock.calls[0]
    expect(url).toBe('/admin/history/1')
    expect(body.keys.map((k: typeof key) => [k.id, k.authorized_start])).toEqual([
      [11, true],
      [12, false],
      [13, false],
      [14, false],
      [16, false],
      [17, false],
      [18, false],
      [19, false]
    ])
    expect(body.keys.filter((k: { authorized_resume: boolean }) => k.authorized_resume)).toEqual([
      expect.objectContaining({ id: 17, generation: 1, authorized_start: false })
    ])
    expect(body.keys[0]).not.toHaveProperty('recording')
    expect(body.keys[0]).not.toHaveProperty('name')
  })
  it('has only an admin delete method and submits the reviewed snapshot', async () => {
    const row = { thread: 'f'.repeat(64), at: '2026-12-25', last_id: 81, turns: 5 }
    expect(historyApi).not.toHaveProperty('remove')
    await historyApi.adminDelete(1, 11, row)
    expect(client.delete).toHaveBeenCalledWith(`/admin/history/1/keys/11/threads/${row.thread}`, {
      data: { confirm: true, last_id: 81, turns: 5 }
    })
  })
})

it('sends an explicit confirmation bound to the owner only for account scope', async () => {
  client.post.mockResolvedValue({ data: {} })
  await historyApi.bulkPreview(42, { scope: 'keys', key_ids: [11, 12] })
  expect(client.post).toHaveBeenLastCalledWith('/admin/history/42/bulk-preview', {
    scope: 'keys',
    key_ids: [11, 12]
  })
  await historyApi.bulkDelete(42, { scope: 'account' }, 'review')
  expect(client.post).toHaveBeenLastCalledWith('/admin/history/42/bulk-delete', {
    scope: 'account',
    confirm_user_id: 42,
    confirm: true,
    token: 'review'
  })
})
