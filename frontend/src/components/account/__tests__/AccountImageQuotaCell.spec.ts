import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import type { AccountImageQuotaState, AccountListItem } from '@/types'
import AccountImageQuotaCell from '../AccountImageQuotaCell.vue'

enableAutoUnmount(afterEach)

const now = new Date(2026, 10, 30, 20, 38).getTime()
const nextReset = new Date(2026, 11, 1, 0, 37).toISOString()

const account: AccountListItem = {
  id: 1,
  name: 'image account',
  platform: 'openai',
  type: 'oauth',
  proxy_id: null,
  concurrency: 1,
  priority: 1,
  status: 'active',
  error_message: null,
  last_used_at: null,
  expires_at: null,
  auto_pause_on_expired: true,
  created_at: new Date(now).toISOString(),
  updated_at: new Date(now).toISOString(),
  schedulable: true,
  rate_limited_at: null,
  rate_limit_reset_at: null,
  overload_until: null,
  temp_unschedulable_until: null,
  temp_unschedulable_reason: null,
  session_window_start: null,
  session_window_end: null,
  session_window_status: null
}

const availableState: AccountImageQuotaState = {
  account_id: account.id,
  backend_id: 'chatgpt_web',
  availability: 'available'
}

function mountCell(props: Partial<InstanceType<typeof AccountImageQuotaCell>['$props']> = {}) {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: { admin: { accounts: { imageQuota: zhAccounts.accounts.imageQuota } } } }
  })

  return mount(AccountImageQuotaCell, {
    props: { account, now, ...props },
    global: { plugins: [i18n] }
  })
}

describe('AccountImageQuotaCell', () => {
  it('shows a skeleton while loading without quota state', () => {
    const wrapper = mountCell({ loading: true, state: null })

    expect(wrapper.find('[data-testid="image-quota-loading"]').exists()).toBe(true)
  })

  it('shows a dash when quota state is missing and loading is finished', () => {
    const wrapper = mountCell({ loading: false, state: null })

    expect(wrapper.text()).toBe('-')
    expect(wrapper.find('[data-testid="image-quota-loading"]').exists()).toBe(false)
  })

  it.each([7, 0])('shows the used count (%i) and an available status pill', (used) => {
    const wrapper = mountCell({ state: { ...availableState, used } })
    const status = wrapper.get('[data-testid="image-quota-status"]')

    expect(wrapper.get('[data-testid="image-quota-cell"]').text()).toContain(`已画 ${used} 张`)
    expect(status.text()).toBe('可用')
    expect(status.classes()).toContain('bg-emerald-100')
  })

  it('marks an estimated reset with a tilde, a tooltip and a dotted underline', () => {
    const wrapper = mountCell({
      state: { ...availableState, availability: 'cooling', resets_at: nextReset, confidence: 'estimated' }
    })
    const timeline = wrapper.get('[data-testid="image-quota-time"]')

    expect(timeline.text()).toBe('~00:37 恢复（还有 3 小时 59 分）')
    expect(timeline.attributes('title')).toBe(zhAccounts.accounts.imageQuota.estimatedHint)
    expect(timeline.classes()).toEqual(expect.arrayContaining(['border-b', 'border-dotted']))
  })

  it('shows the account error and its message when disabled because of an error', () => {
    const errorMessage = '上游账号检查失败'
    const wrapper = mountCell({
      state: {
        ...availableState,
        availability: 'disabled',
        disabled_reason: 'error',
        error_message: errorMessage
      }
    })

    expect(wrapper.get('[data-testid="image-quota-status"]').text()).toBe('账号异常')
    expect(wrapper.get('[title]').text()).toBe(errorMessage)
  })

  it('shows when a temporary block lifts using the account timestamp', () => {
    const wrapper = mountCell({
      account: { ...account, temp_unschedulable_until: nextReset },
      state: { ...availableState, availability: 'blocked' }
    })

    expect(wrapper.get('[data-testid="image-quota-status"]').text()).toBe('临时封锁')
    expect(wrapper.get('[data-testid="image-quota-cell"]').text()).toContain('00:37 解除')
  })

  it('requests quota on mount without forcing a refresh', () => {
    const requestImageQuota = vi.fn()
    mountCell({ requestImageQuota })

    expect(requestImageQuota).toHaveBeenCalledTimes(1)
    const [requestedAccount, options] = requestImageQuota.mock.calls[0]
    expect(requestedAccount).toEqual(account)
    expect(options).toBeUndefined()
  })

  it('forces a quota request when the manual refresh token changes', async () => {
    const requestImageQuota = vi.fn()
    const wrapper = mountCell({ requestImageQuota, manualRefreshToken: 0 })
    requestImageQuota.mockClear()

    await wrapper.setProps({ manualRefreshToken: 1 })

    expect(requestImageQuota).toHaveBeenCalledTimes(1)
    expect(requestImageQuota).toHaveBeenCalledWith(account, { force: true })
  })

  it('can mount and observe a manual refresh with a null request callback', async () => {
    const errorHandler = vi.fn()
    const i18n = createI18n({ legacy: false, locale: 'zh' })
    const wrapper = mount(AccountImageQuotaCell, {
      props: { account, now, requestImageQuota: null },
      global: { plugins: [i18n], config: { errorHandler } }
    })

    await wrapper.setProps({ manualRefreshToken: 1 })

    expect(errorHandler).not.toHaveBeenCalled()
    expect(wrapper.text()).toBe('-')
  })
})
