import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import RateCheckDialog from '../RateCheckDialog.vue'
import { compareRate } from '../rateCheck'
import type { AdminGroup } from '@/types'

const api = vi.hoisted(() => ({
  accounts: { getUpstreamBillingRatesWithEtag: vi.fn(), checkBillingRates: vi.fn() },
  groups: { getAll: vi.fn(), getById: vi.fn(), update: vi.fn() }
}))
vi.mock('@/api/admin', () => ({ adminAPI: api }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, args = {}) => key + JSON.stringify(args) }) }))
const groups = [1.5, 1.88, 1.88, 1.88].map((rate_multiplier, i) => ({
  id: i + 1, name: 'Group ' + (i + 1), rate_multiplier, status: 'active'
} as AdminGroup))
const first = { account_id: 553, name: 'linlong', group_ids: [2, 3, 4, 1], status: 'ok' as const, rate: 0.16 }
const index = (ids: number[], total = ids.length) => ({ data: { items: ids.map(account_id => ({ account_id })), page_size: ids.length, total } })
function mountDialog() {
  return mount(RateCheckDialog, { props: { userId: 17 }, global: { stubs: {
    BaseDialog: { props: ['show'], template: '<section v-if="show"><slot /></section>' },
    HelpTooltip: true, Icon: true
  } } })
}

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.clear()
  api.groups.getAll.mockResolvedValue(groups)
  api.accounts.getUpstreamBillingRatesWithEtag.mockResolvedValue(index([553, 607, 608, 609]))
  api.accounts.checkBillingRates.mockResolvedValue([
    first, { account_id: 607, status: 'unsupported' }, { account_id: 608, status: 'failed', rate: 0.99 },
    { ...first, account_id: 609, name: 'Second', rate: 0.15 }
  ])
})

describe('manual rate check', () => {
  it('shows one account with its lowest group and folds the three remaining groups', async () => {
    const w = mountDialog()
    await flushPromises()
    expect(w.findAll('[data-account]')).toHaveLength(1)
    const row = w.get('[data-account="553"]')
    expect(row.text()).toContain('1.6×')
    expect(row.get('[data-group="1"]').text()).toContain('1.5×')
    expect(row.findAll('[data-group]')).toHaveLength(1)
    expect(row.get('[aria-expanded]').text()).toBe('+3')
    await row.get('[aria-expanded]').trigger('click')
    expect(row.findAll('[data-group]')).toHaveLength(4)
    await row.get('[role="cell"]:last-child button').trigger('click')
    expect(w.emitted('edit')).toEqual([[553]])
    await w.get('[data-testid="rates-all"]').trigger('click')
    expect(w.findAll('[data-account]')).toHaveLength(2)
    expect(w.text()).toContain('rateCheck.failed')
    expect(w.text()).toContain('rateCheck.unsupported')
    expect(w.text()).not.toContain('0.99×')
    w.unmount()
  })
  it('keeps equality, inactive groups and duplicate bindings out of warnings', () => {
    const byId = new Map(groups.map(g => [g.id, g]))
    byId.set(2, { ...groups[1], rate_multiplier: 1.4 })
    byId.set(3, { ...groups[2], rate_multiplier: 0.5, status: 'inactive' })
    expect(compareRate({ ...first, rate: 0.14 }, byId, 10).risk).toEqual([])
    expect(compareRate({ ...first, group_ids: [1, 2, 1, 3] }, byId, 10).risk.map(g => g.id)).toEqual([2, 1])
  })
  it('recalculates locally and preserves the last successful check across a failure', async () => {
    const w = mountDialog()
    await flushPromises()
    await w.get('[data-testid="rate-factor"]').setValue('9')
    expect(w.findAll('[data-account]')).toHaveLength(0)
    expect(api.accounts.checkBillingRates).toHaveBeenCalledTimes(1)
    api.accounts.checkBillingRates.mockRejectedValueOnce(new Error('timeout'))
    await w.get('[data-testid="rate-recheck"]').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('rateCheck.noResults')
    w.unmount()
    api.accounts.checkBillingRates.mockResolvedValueOnce([{ ...first, rate: 0.2 }])
    const next = mountDialog()
    await flushPromises()
    await next.get('[data-testid="rates-changed"]').trigger('click')
    expect(next.get('[data-account]').text()).toContain('0.16× →')
    expect(next.get('[data-account]').text()).toContain('+25%')
    expect(next.get('[data-account]').text()).toContain('1.8×')
    next.unmount()
  })
  it('reads every page and checks each account once in bounded batches', async () => {
    const ids = Array.from({ length: 10 }, (_, i) => i + 1)
    api.accounts.getUpstreamBillingRatesWithEtag.mockResolvedValueOnce(index(ids, 20)).mockResolvedValueOnce(index(ids.map(id => id + 9), 20))
    api.accounts.checkBillingRates.mockImplementation(async (batch: number[]) => batch.map(account_id => ({ ...first, account_id })))
    const w = mountDialog()
    await flushPromises()
    expect(w.findAll('[data-account]')).toHaveLength(19)
    expect(api.accounts.checkBillingRates.mock.calls.map(([batch]) => batch.length)).toEqual([8, 8, 3])
    expect(api.accounts.getUpstreamBillingRatesWithEtag).toHaveBeenCalledWith(2, 100, { type: 'apikey', status: 'active', sort_by: 'id', sort_order: 'asc' }, expect.anything())
    w.unmount()
  })
  it('requires an explicit save, handles external changes and updates all bound accounts', async () => {
    api.groups.getById.mockResolvedValue({ ...groups[0], rate_multiplier: 1.4 })
    api.groups.update.mockResolvedValue({ ...groups[0], rate_multiplier: 1.6 })
    const w = mountDialog()
    await flushPromises()
    await w.get('[data-group]').trigger('click')
    await w.get('[data-testid="group-rate"]').setValue('1.6')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.groups.update).not.toHaveBeenCalled()
    expect(w.text()).toContain('rateCheck.conflict')
    expect(w.findAll('[data-account]')).toHaveLength(2)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.groups.update).toHaveBeenCalledWith(1, { rate_multiplier: 1.6 })
    expect(w.findAll('[data-account]')).toHaveLength(0)
    expect(api.accounts.checkBillingRates).toHaveBeenCalledTimes(1)
    w.unmount()
  })
  it('cancels on close and never commits an incomplete check', async () => {
    let release!: (results: unknown[]) => void
    api.accounts.checkBillingRates.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    const w = mountDialog()
    await flushPromises()
    const signal = api.accounts.checkBillingRates.mock.calls[0][1]
    w.unmount()
    expect(signal.aborted).toBe(true)
    release([first])
    await flushPromises()
    expect(localStorage.getItem('account-rate-check:v1:17')).toBeNull()
  })
})
