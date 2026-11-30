import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import type { ImageQuotaPoolSummary } from '@/types'
import ImageQuotaPoolPanel from '../ImageQuotaPoolPanel.vue'

enableAutoUnmount(afterEach)

const now = new Date(2026, 10, 30, 20, 38)
const nextReset = new Date(2026, 11, 1, 0, 37)
const summary: ImageQuotaPoolSummary = {
  backend_id: 'chatgpt_web',
  eligible: true,
  available: 3,
  cooling: 8,
  disabled: 2,
  blocked: 1,
  total: 14,
  next_reset_at: nextReset.toISOString(),
  recovery: [
    { at: now.toISOString(), cumulative: 3 },
    { at: nextReset.toISOString(), cumulative: 5 },
    { at: new Date(2026, 11, 1, 4, 5).toISOString(), cumulative: 11 }
  ]
}

const poolError = '[data-testid="image-quota-pool-error"]'
const statCards = '[data-testid^="image-quota-stat-"]'
const recovery = '[data-testid="image-quota-recovery"]'
const breakdown = '[data-testid="image-quota-breakdown"]'
const nextResetRow = '[data-testid="image-quota-next-reset"]'

function mountPanel(
  locale: 'zh' | 'en' = 'zh',
  props: Partial<InstanceType<typeof ImageQuotaPoolPanel>['$props']> = {}
) {
  const i18n = createI18n({
    legacy: false,
    locale,
    messages: {
      en: { admin: { accounts: { imageQuota: enAccounts.accounts.imageQuota } } },
      zh: { admin: { accounts: { imageQuota: zhAccounts.accounts.imageQuota } } }
    }
  })

  return mount(ImageQuotaPoolPanel, {
    props: { summary, groupName: '图片组', now: now.getTime(), ...props },
    global: { plugins: [i18n] }
  })
}

function childTexts(element: Element) {
  return Array.from(element.children, (child) => child.textContent?.trim() ?? '')
}

describe('ImageQuotaPoolPanel', () => {
  it('shows the four summary counts in their labeled stat cards', () => {
    const wrapper = mountPanel()
    const expected = {
      available: ['3', '此刻可用'],
      cooling: ['8', '配额冷却中'],
      disabled: ['2', '已禁用'],
      total: ['14', '分组总数']
    }

    expect(wrapper.findAll(statCards)).toHaveLength(4)
    for (const [key, text] of Object.entries(expected)) {
      const card = wrapper.get(`[data-testid="image-quota-stat-${key}"]`)
      expect(childTexts(card.element)).toEqual(text)
    }
  })

  it.each([
    { locale: 'zh', nowLabel: '现在' },
    { locale: 'en', nowLabel: 'Now' }
  ] as const)('shows cumulative counts and no percentage text in $locale', ({ locale, nowLabel }) => {
    const wrapper = mountPanel(locale)
    const rows = wrapper.get(recovery).element.children

    expect(Array.from(rows, (row) => childTexts(row).filter(Boolean)))
      .toEqual([[nowLabel, '3'], ['00:37', '5'], ['04:05', '11']])
    expect(wrapper.get('[data-testid="image-quota-pool"]').text()).not.toContain('%')
  })

  it('shows the count for each of the four availability states', () => {
    const wrapper = mountPanel()

    expect(Array.from(wrapper.get(breakdown).element.children, childTexts)).toEqual([
      ['3', '可用'],
      ['8', '配额冷却'],
      ['2', '已禁用'],
      ['1', '临时封锁']
    ])
  })

  it('shows the next reset and removes it when that time is reached', async () => {
    const wrapper = mountPanel()

    expect(wrapper.get(nextResetRow).text()).toBe('下一个账号 00:37 恢复（还有 3 小时 59 分）')

    await wrapper.setProps({ now: nextReset.getTime() })

    expect(wrapper.find(nextResetRow).exists()).toBe(false)
  })

  it('emits refresh when the refresh button is clicked', async () => {
    const wrapper = mountPanel()
    const button = wrapper.get('button')

    expect(button.text()).toBe('刷新')
    await button.trigger('click')

    expect(wrapper.emitted('refresh')).toEqual([[]])
  })

  it.each([
    { locale: 'zh', errorText: '出图池取数失败，点“刷新”重试' },
    { locale: 'en', errorText: 'Failed to load the image pool — click Refresh to retry' }
  ] as const)('offers a retry with no summary in $locale', async ({ locale, errorText }) => {
    const wrapper = mountPanel(locale, { summary: null, error: true })
    const button = wrapper.get('button')

    expect(wrapper.get('h2').text()).toContain('chatgpt_web')
    expect(wrapper.get(poolError).text()).toBe(errorText)
    expect(wrapper.findAll([statCards, recovery, breakdown, nextResetRow].join(', '))).toHaveLength(0)
    expect(button.element.disabled).toBe(false)

    await button.trigger('click')

    expect(wrapper.emitted('refresh')).toEqual([[]])
  })

  it.each([false, undefined])('hides the numbers when eligibility is %s even with an error', (eligible) => {
    const wrapper = mountPanel('zh', { summary: { ...summary, eligible }, error: true })

    expect(wrapper.find(poolError).exists()).toBe(true)
    expect(wrapper.findAll([statCards, recovery, breakdown, nextResetRow].join(', '))).toHaveLength(0)
  })

  it('keeps the numbers and next reset visible with an error and an eligible summary', () => {
    const wrapper = mountPanel('zh', { error: true })

    expect(wrapper.find(poolError).exists()).toBe(true)
    expect(wrapper.findAll(statCards)).toHaveLength(4)
    expect(wrapper.find(recovery).exists()).toBe(true)
    expect(wrapper.find(breakdown).exists()).toBe(true)
    expect(wrapper.find(nextResetRow).exists()).toBe(true)
  })

  it('disables refresh while loading', async () => {
    const wrapper = mountPanel('zh', { summary: null, error: true, loading: true })
    const button = wrapper.get('button')

    expect(button.element.disabled).toBe(true)
    await button.trigger('click')

    expect(wrapper.emitted('refresh')).toBeUndefined()
  })
})
