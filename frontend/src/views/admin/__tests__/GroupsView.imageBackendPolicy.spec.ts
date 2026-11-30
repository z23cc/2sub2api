import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AdminGroup } from '@/types'
import GroupsView from '@/views/admin/GroupsView.vue'

const mocks = vi.hoisted(() => ({
  listGroups: vi.fn(),
  createGroup: vi.fn(),
  updateGroup: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      list: mocks.listGroups,
      create: mocks.createGroup,
      update: mocks.updateGroup,
      getModelAllowlistCandidates: mocks.getModelAllowlistCandidates,
      getUsageSummary: mocks.getUsageSummary,
      getCapacitySummary: mocks.getCapacitySummary,
      getLiveCapability: mocks.getLiveCapability,
      getAll: vi.fn().mockResolvedValue([]),
      duplicate: vi.fn(),
      delete: vi.fn(),
      updateSortOrder: vi.fn()
    },
    accounts: { list: vi.fn(), getById: vi.fn() }
  }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({ isCurrentStep: vi.fn(() => false), nextStep: vi.fn() })
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const baseGroup = {
  id: 42, name: 'Free accounts', description: null, platform: 'openai', rate_multiplier: 1, rpm_limit: 0,
  is_exclusive: false, status: 'active', subscription_type: 'standard',
  daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: null,
  allow_image_generation: true, allow_batch_image_generation: false,
  peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1,
  claude_code_only: false, fallback_group_id: null, fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false, require_oauth_only: false, require_privacy_set: false,
  force_openai_fast: false, free_openai_fast: false, free_openai_ultrafast: false, codex_cli_only: false, block_subagents: false,
  model_routing: null, model_routing_enabled: false, mcp_xml_inject: true, supported_model_scopes: [],
  // 部分写法：excel 被禁用，codex 与 openai_api 未提及但仍会被路由尝试
  image_backend_policy: { order: ['chatgpt_web'], disabled: ['excel_bps'] },
  account_count: 1, active_account_count: 1, rate_limited_account_count: 0, sort_order: 10,
  created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z'
} as unknown as AdminGroup

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  template: `<div><div v-for="row in data" :key="row.id" :data-testid="'group-row-' + row.id">
    <slot name="cell-name" :value="row.name" :row="row" /><slot name="cell-actions" :row="row" />
  </div></div>`
})

function mountView() {
  return mount(GroupsView, {
    global: {
      stubs: {
        AppLayout: defineComponent({ template: '<main><slot /></main>' }),
        TablePageLayout: defineComponent({ template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>' }),
        DataTable: DataTableStub,
        BaseDialog: defineComponent({ props: { show: Boolean }, template: '<div v-if="show"><slot /><slot name="footer" /></div>' }),
        Pagination: true, ConfirmDialog: true, EmptyState: true, Select: true, PlatformIcon: true, Icon: true,
        GroupCapacityBadge: true, GroupRateMultipliersModal: true, GroupRPMOverridesModal: true, VueDraggable: true
      }
    }
  })
}

type Wrapper = ReturnType<typeof mountView>

const buttonByText = (wrapper: Wrapper, text: string) =>
  wrapper.findAll('button').find((button) => button.text() === text)

const rowIds = (wrapper: Wrapper, form: 'create' | 'edit') =>
  wrapper
    .findAll(`[data-testid^="${form}-image-backend-row-"]`)
    .map((row) => row.attributes('data-testid')!.replace(`${form}-image-backend-row-`, ''))

const isChecked = (wrapper: Wrapper, testId: string) =>
  (wrapper.get(`[data-testid="${testId}"]`).element as HTMLInputElement).checked

async function openCreateAsOpenAI(wrapper: Wrapper) {
  await buttonByText(wrapper, 'admin.groups.createGroup')!.trigger('click')
  await flushPromises()
  // 默认平台是 anthropic，此时不显示该配置
  expect(wrapper.find('[data-testid="create-image-backend-policy"]').exists()).toBe(false)
  const platform = wrapper.findAllComponents({ name: 'Select' }).find((c) =>
    (c.props('options') as Array<{ value: string }> | undefined)?.some((o) => o.value === 'openai') &&
    c.props('modelValue') === 'anthropic'
  )
  expect(platform).toBeDefined()
  platform!.vm.$emit('update:modelValue', 'openai')
  await flushPromises()
  await wrapper.get('#create-group-form input[type="text"]').setValue('Image group')
}

async function openEdit(wrapper: Wrapper, id: number) {
  await wrapper.get(`[data-testid="group-row-${id}"]`).findAll('button').find((b) => b.text() === 'common.edit')!.trigger('click')
  await flushPromises()
}

describe('GroupsView image backend policy', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.clearAllMocks()
    mocks.listGroups.mockResolvedValue({
      items: [
        baseGroup,
        { ...baseGroup, id: 43, name: 'Plus accounts', image_backend_policy: null },
        { ...baseGroup, id: 44, name: 'Claude', platform: 'anthropic', image_backend_policy: null }
      ],
      total: 3, page: 1, page_size: 20, pages: 1
    })
    mocks.createGroup.mockResolvedValue(baseGroup)
    mocks.updateGroup.mockResolvedValue(baseGroup)
    mocks.getModelAllowlistCandidates.mockResolvedValue([])
    mocks.getUsageSummary.mockResolvedValue([])
    mocks.getCapacitySummary.mockResolvedValue([])
    mocks.getLiveCapability.mockResolvedValue({ supported: false })
  })
  afterEach(() => vi.restoreAllMocks())

  it('omits the policy on create while the toggle is off', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openCreateAsOpenAI(wrapper)

    expect(wrapper.get('[data-testid="create-image-backend-policy"]').attributes('aria-checked')).toBe('false')
    await wrapper.get('#create-group-form').trigger('submit')
    await flushPromises()

    const payload = mocks.createGroup.mock.calls[0][0]
    expect(payload.platform).toBe('openai')
    expect(payload.image_backend_policy).toBeUndefined()
    expect(payload).not.toHaveProperty('image_backend_policy_enabled')
    expect(payload).not.toHaveProperty('image_backend_order')
    wrapper.unmount()
  })

  it('creates with an ordered policy: chatgpt_web first, codex disabled', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openCreateAsOpenAI(wrapper)

    await wrapper.get('[data-testid="create-image-backend-policy"]').trigger('click')
    // 开启时默认勾选与默认路由一致，chatgpt_web 不勾选
    expect(rowIds(wrapper, 'create')).toEqual(['excel_bps', 'openai_codex_direct', 'openai_api', 'chatgpt_web'])
    expect(isChecked(wrapper, 'create-image-backend-chatgpt_web')).toBe(false)
    expect(wrapper.get('[data-testid="create-image-backend-up-excel_bps"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="create-image-backend-chatgpt_web"]').trigger('change')
    for (let i = 0; i < 3; i++) {
      await wrapper.get('[data-testid="create-image-backend-up-chatgpt_web"]').trigger('click')
    }
    await wrapper.get('[data-testid="create-image-backend-openai_codex_direct"]').trigger('change')
    expect(rowIds(wrapper, 'create')).toEqual(['chatgpt_web', 'excel_bps', 'openai_api', 'openai_codex_direct'])
    expect(wrapper.find('[data-testid="create-image-backend-up-openai_codex_direct"]').exists()).toBe(false)

    await wrapper.get('#create-group-form').trigger('submit')
    await flushPromises()

    expect(mocks.createGroup).toHaveBeenCalledWith(expect.objectContaining({
      image_backend_policy: {
        order: ['chatgpt_web', 'excel_bps', 'openai_api'],
        disabled: ['openai_codex_direct']
      }
    }))
    wrapper.unmount()
  })

  it('backfills a saved policy and resubmits it with the same routing', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openEdit(wrapper, 42)

    expect(wrapper.get('[data-testid="edit-image-backend-policy"]').attributes('aria-checked')).toBe('true')
    expect(rowIds(wrapper, 'edit')).toEqual(['chatgpt_web', 'openai_codex_direct', 'openai_api', 'excel_bps'])
    expect(isChecked(wrapper, 'edit-image-backend-chatgpt_web')).toBe(true)
    expect(isChecked(wrapper, 'edit-image-backend-openai_codex_direct')).toBe(true)
    expect(isChecked(wrapper, 'edit-image-backend-openai_api')).toBe(true)
    expect(isChecked(wrapper, 'edit-image-backend-excel_bps')).toBe(false)

    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()

    expect(mocks.updateGroup).toHaveBeenCalledWith(42, expect.objectContaining({
      image_backend_policy: {
        order: ['chatgpt_web', 'openai_codex_direct', 'openai_api'],
        disabled: ['excel_bps']
      }
    }))
    wrapper.unmount()
  })

  it('sends {} to clear the policy when the toggle is turned off', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openEdit(wrapper, 42)

    await wrapper.get('[data-testid="edit-image-backend-policy"]').trigger('click')
    expect(wrapper.find('[data-testid="edit-image-backend-row-chatgpt_web"]').exists()).toBe(false)
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()

    const [id, payload] = mocks.updateGroup.mock.calls[0]
    expect(id).toBe(42)
    expect(payload.image_backend_policy).toEqual({})
    expect(payload).not.toHaveProperty('image_backend_policy_enabled')
    expect(payload).not.toHaveProperty('image_backend_order')
    wrapper.unmount()
  })

  it('shows a group without a policy as off with the default order behind the toggle', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openEdit(wrapper, 43)

    expect(wrapper.get('[data-testid="edit-image-backend-policy"]').attributes('aria-checked')).toBe('false')
    await wrapper.get('[data-testid="edit-image-backend-policy"]').trigger('click')
    expect(rowIds(wrapper, 'edit')).toEqual(['excel_bps', 'openai_codex_direct', 'openai_api', 'chatgpt_web'])
    wrapper.unmount()
  })

  it('leaves non-openai groups untouched', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openEdit(wrapper, 44)

    expect(wrapper.find('[data-testid="edit-image-backend-policy"]').exists()).toBe(false)
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()

    expect(mocks.updateGroup.mock.calls[0][1].image_backend_policy).toBeUndefined()
    wrapper.unmount()
  })
})
