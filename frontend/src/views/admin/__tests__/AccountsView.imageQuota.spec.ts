import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, shallowMount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import type { BatchImageQuotaResponse, getBatchImageQuota as getBatchImageQuotaRequest } from '@/api/admin/accounts'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import { loadLocaleMessages } from '@/i18n'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import AccountsView from '../AccountsView.vue'

const { listAccounts, getBatchImageQuota, getBatchUsage } = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  getBatchImageQuota: vi.fn<typeof getBatchImageQuotaRequest>(),
  getBatchUsage: vi.fn().mockResolvedValue({ usage: {}, errors: {} })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      getBatchImageQuota,
      getBatchUsage,
      getBatchTodayStats: vi.fn().mockResolvedValue({ stats: {} }),
      getManagementCapabilities: vi.fn().mockResolvedValue({ concurrency_upgrade_enabled: false }),
      getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({ enabled: false }),
      getPerformance: vi.fn().mockResolvedValue({})
    },
    proxies: { getAll: vi.fn().mockResolvedValue([]) },
    groups: { getAll: vi.fn().mockResolvedValue([{ id: 7, name: 'Images' }, { id: 8, name: 'Other' }]) },
    ops: { getMetricThresholds: vi.fn().mockResolvedValue({}) }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showWarning: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false })
}))

enableAutoUnmount(afterEach)

const panelSelector = '[data-testid="image-quota-pool"]'
const errorSelector = '[data-testid="image-quota-pool-error"]'
const account = {
  id: 42,
  name: 'image account',
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  schedulable: true
}

function quotaResponse(eligible: boolean): BatchImageQuotaResponse {
  return {
    accounts: {},
    summary: {
      backend_id: 'chatgpt_web',
      eligible,
      available: 1,
      cooling: 0,
      disabled: 0,
      blocked: 0,
      total: 1,
      recovery: []
    }
  }
}

function deferQuotaResponse() {
  let resolve!: (response: BatchImageQuotaResponse) => void
  const promise = new Promise<BatchImageQuotaResponse>((complete) => { resolve = complete })
  return { promise, resolve }
}

function rejectGroupQuotaRequest() {
  const error = new Error('quota unavailable')
  const logError = console.error.bind(console)
  const logSpy = vi.spyOn(console, 'error').mockImplementation((message, ...args) => {
    if (args[0] !== error) logError(message, ...args)
  })
  onTestFinished(() => { logSpy.mockRestore() })
  getBatchImageQuota.mockRejectedValueOnce(error)
}

function mountView() {
  const i18n = createI18n({
    legacy: false,
    locale: 'en',
    missingWarn: false,
    fallbackWarn: false,
    messages: { en: { admin: enAccounts } }
  })

  return shallowMount(AccountsView, {
    global: {
      plugins: [i18n],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /></div>' },
        DataTable: false,
        ImageQuotaPoolPanel: false,
        AccountImageQuotaCell: false
      }
    }
  })
}

function selectGroup(wrapper: ReturnType<typeof mountView>, group: number) {
  wrapper.getComponent(AccountTableFilters).vm.$emit('update:filters', { group })
}

describe('admin AccountsView image quota', () => {
  beforeEach(() => {
    localStorage.clear()
    listAccounts.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    getBatchImageQuota.mockReset()
    getBatchUsage.mockClear()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows the group pool with an error after the group quota request fails', async () => {
    rejectGroupQuotaRequest()
    const wrapper = mountView()
    await flushPromises()

    selectGroup(wrapper, 7)
    await flushPromises()

    expect(getBatchImageQuota.mock.calls).toEqual([[{ groupId: 7, backendId: 'chatgpt_web' }]])
    const panel = wrapper.get(panelSelector)
    expect(panel.text()).toContain('Group: Images')
    expect(panel.get(errorSelector).text()).toBe('Failed to load the image pool — click Refresh to retry')
  })

  it.each([false, true])('only shows the group pool when eligibility is true (eligible: %s)', async (eligible) => {
    getBatchImageQuota.mockResolvedValueOnce(quotaResponse(eligible))
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find(panelSelector).exists()).toBe(false)
    expect(getBatchImageQuota).not.toHaveBeenCalled()

    selectGroup(wrapper, 7)
    await flushPromises()

    expect(getBatchImageQuota.mock.calls).toEqual([[{ groupId: 7, backendId: 'chatgpt_web' }]])
    expect(wrapper.find(panelSelector).exists()).toBe(eligible)
    expect(wrapper.find(errorSelector).exists()).toBe(false)
  })

  it('keeps the error and panel visible during a retry and clears the error on success', async () => {
    rejectGroupQuotaRequest()
    const retry = deferQuotaResponse()
    getBatchImageQuota.mockReturnValueOnce(retry.promise)
    const wrapper = mountView()
    await flushPromises()
    selectGroup(wrapper, 7)
    await flushPromises()

    await wrapper.get(panelSelector).get('button').trigger('click')

    expect(getBatchImageQuota).toHaveBeenCalledTimes(2)
    expect(getBatchImageQuota).toHaveBeenLastCalledWith({ groupId: 7, backendId: 'chatgpt_web' })
    expect(wrapper.get(panelSelector).get('button').element.disabled).toBe(true)
    expect(wrapper.find(errorSelector).exists()).toBe(true)

    retry.resolve(quotaResponse(true))
    await flushPromises()

    expect(wrapper.get(panelSelector).get('button').element.disabled).toBe(false)
    expect(wrapper.find(errorSelector).exists()).toBe(false)
  })

  it('clears the previous group summary and error while the next group is loading', async () => {
    getBatchImageQuota.mockResolvedValueOnce(quotaResponse(true))
    const wrapper = mountView()
    await flushPromises()
    selectGroup(wrapper, 7)
    await flushPromises()
    const panel = wrapper.get(panelSelector)
    expect(panel.find('[data-testid="image-quota-stat-total"]').exists()).toBe(true)

    rejectGroupQuotaRequest()
    await panel.get('button').trigger('click')
    await flushPromises()
    expect(panel.find(errorSelector).exists()).toBe(true)
    expect(panel.find('[data-testid="image-quota-stat-total"]').exists()).toBe(true)

    const newGroup = deferQuotaResponse()
    getBatchImageQuota.mockReturnValueOnce(newGroup.promise)
    selectGroup(wrapper, 8)
    await nextTick()

    expect(getBatchImageQuota).toHaveBeenLastCalledWith({ groupId: 8, backendId: 'chatgpt_web' })
    expect(wrapper.find(panelSelector).exists()).toBe(false)

    newGroup.resolve(quotaResponse(true))
    await flushPromises()
    expect(wrapper.get(panelSelector).text()).toContain('Group: Other')
    expect(wrapper.find(errorSelector).exists()).toBe(false)
  })

  it('requests and renders per-account image quota in the mobile table', async () => {
    await loadLocaleMessages('en')
    vi.useFakeTimers()
    const matchMedia = window.matchMedia.bind(window)
    const matchMediaSpy = vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...matchMedia(query),
      matches: query !== '(min-width: 768px)'
    }))
    onTestFinished(() => { matchMediaSpy.mockRestore() })
    listAccounts.mockResolvedValueOnce({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchImageQuota.mockResolvedValueOnce({
      ...quotaResponse(true),
      accounts: {
        [account.id]: { account_id: account.id, backend_id: 'chatgpt_web', availability: 'available', used: 4 }
      }
    })
    const wrapper = mountView()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()

    expect(getBatchImageQuota.mock.calls).toEqual([[{ accountIds: [42], backendId: 'chatgpt_web' }]])
    expect(wrapper.get('[data-field="image_quota"] [data-testid="image-quota-cell"]').text()).toContain('4 drawn')
    expect(wrapper.getComponent(AccountUsageCell).props('requestBatchedUsage')).toBeNull()
    expect(getBatchUsage).not.toHaveBeenCalled()
  })
})
