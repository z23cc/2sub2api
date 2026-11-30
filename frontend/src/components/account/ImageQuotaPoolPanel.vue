<template>
  <section
    class="mt-3 rounded-xl border border-gray-200 bg-white p-3 dark:border-dark-700 dark:bg-dark-800/50"
    data-testid="image-quota-pool"
    :aria-busy="loading"
  >
    <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h2 class="text-sm font-semibold text-gray-900 dark:text-white">
          {{ t('admin.accounts.imageQuota.pool.title', { backend: summary?.backend_id || CHATGPT_WEB_IMAGE_BACKEND }) }}
        </h2>
        <span class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.imageQuota.pool.scope', { group: groupName }) }}
        </span>
        <span v-if="nextResetText" class="text-xs text-amber-700 dark:text-amber-300" data-testid="image-quota-next-reset">
          {{ nextResetText }}
        </span>
        <span v-if="error" class="text-xs text-red-500" role="alert" data-testid="image-quota-pool-error">
          {{ t('admin.accounts.imageQuota.pool.loadFailed') }}
        </span>
      </div>
      <button type="button" class="btn btn-secondary px-2 py-1 text-xs" :disabled="loading" @click="emit('refresh')">
        <Icon name="refresh" size="xs" :class="['mr-1', loading ? 'animate-spin' : '']" />
        {{ t('admin.accounts.imageQuota.pool.refresh') }}
      </button>
    </div>

    <div v-if="data" class="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)]">
      <div class="grid grid-cols-4 gap-2">
        <div
          v-for="stat in stats"
          :key="stat.key"
          :class="['rounded-lg px-2 py-1.5', stat.boxClass]"
          :data-testid="`image-quota-stat-${stat.key}`"
        >
          <div :class="['text-lg font-semibold leading-tight tabular-nums', stat.valueClass]">{{ stat.value }}</div>
          <div class="truncate text-[11px] text-gray-500 dark:text-gray-400" :title="stat.label">{{ stat.label }}</div>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <div v-if="recoveryBars.length > 0">
          <div class="mb-1 text-[11px] text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.imageQuota.pool.recoveryTitle') }}
          </div>
          <div class="space-y-0.5" data-testid="image-quota-recovery">
            <div v-for="(bar, index) in recoveryBars" :key="index" class="flex items-center gap-2 text-[11px]">
              <span class="w-11 shrink-0 tabular-nums text-gray-500 dark:text-gray-400">
                {{ bar.isNow ? t('admin.accounts.imageQuota.pool.now') : bar.time }}
              </span>
              <span class="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700">
                <span class="block h-full rounded-full bg-emerald-500" :style="{ width: `${bar.widthPercent}%` }"></span>
              </span>
              <span class="w-8 shrink-0 text-right font-medium tabular-nums text-gray-700 dark:text-gray-200">
                {{ bar.cumulative }}
              </span>
            </div>
          </div>
        </div>

        <div>
          <div class="mb-1 text-[11px] text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.imageQuota.pool.breakdownTitle') }}
          </div>
          <div class="flex flex-wrap gap-1.5" data-testid="image-quota-breakdown">
            <span
              v-for="item in breakdown"
              :key="item.key"
              :class="['inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px]', item.count > 0 ? item.pillClass : 'bg-gray-100 text-gray-400 dark:bg-dark-700 dark:text-gray-500']"
            >
              <span class="font-semibold tabular-nums">{{ item.count }}</span>
              <span>{{ item.label }}</span>
            </span>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { ImageQuotaPoolSummary } from '@/types'
import { CHATGPT_WEB_IMAGE_BACKEND, buildImageQuotaRecoveryBars, formatImageQuotaClock, formatImageQuotaDuration } from '@/utils/imageQuota'

const props = withDefaults(
  defineProps<{
    // 首次取数失败时为 null：面板仍渲染标题、错误行和刷新按钮
    summary?: ImageQuotaPoolSummary | null
    groupName: string
    now: number
    loading?: boolean
    error?: boolean
  }>(),
  { summary: null, loading: false, error: false }
)

const emit = defineEmits<{ refresh: [] }>()

const { t } = useI18n()

const nowDate = computed(() => new Date(props.now))

// 只有确认该分组路由此后端时才展示数字
const data = computed(() => (props.summary?.eligible === true ? props.summary : null))

const stats = computed(() => {
  const summary = data.value
  if (!summary) return []
  return [
    {
      key: 'available',
      label: t('admin.accounts.imageQuota.pool.available'),
      value: summary.available,
      boxClass: 'bg-emerald-50 dark:bg-emerald-900/20',
      valueClass: summary.available > 0 ? 'text-emerald-700 dark:text-emerald-300' : 'text-red-600 dark:text-red-400'
    },
    {
      key: 'cooling',
      label: t('admin.accounts.imageQuota.pool.cooling'),
      value: summary.cooling,
      boxClass: 'bg-amber-50 dark:bg-amber-900/20',
      valueClass: 'text-amber-700 dark:text-amber-300'
    },
    {
      key: 'disabled',
      label: t('admin.accounts.imageQuota.pool.disabled'),
      value: summary.disabled,
      boxClass: 'bg-gray-50 dark:bg-dark-700/50',
      valueClass: 'text-gray-700 dark:text-gray-200'
    },
    {
      key: 'total',
      label: t('admin.accounts.imageQuota.pool.total'),
      value: summary.total,
      boxClass: 'bg-gray-50 dark:bg-dark-700/50',
      valueClass: 'text-gray-900 dark:text-white'
    }
  ]
})

const breakdown = computed(() => {
  const summary = data.value
  if (!summary) return []
  return [
    {
      key: 'available',
      label: t('admin.accounts.imageQuota.pool.breakdownAvailable'),
      count: summary.available,
      pillClass: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300'
    },
    {
      key: 'cooling',
      label: t('admin.accounts.imageQuota.pool.breakdownCooling'),
      count: summary.cooling,
      pillClass: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300'
    },
    {
      key: 'disabled',
      label: t('admin.accounts.imageQuota.pool.breakdownDisabled'),
      count: summary.disabled,
      pillClass: 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300'
    },
    {
      key: 'blocked',
      label: t('admin.accounts.imageQuota.pool.breakdownBlocked'),
      count: summary.blocked,
      pillClass: 'bg-orange-100 text-orange-700 dark:bg-orange-900/40 dark:text-orange-300'
    }
  ]
})

const recoveryBars = computed(() => (data.value ? buildImageQuotaRecoveryBars(data.value, nowDate.value) : []))

const nextResetText = computed(() => {
  if (!data.value?.next_reset_at) return ''
  const at = new Date(data.value.next_reset_at)
  const remainingMs = at.getTime() - props.now
  if (remainingMs <= 0) return ''
  const duration = formatImageQuotaDuration(remainingMs)
  return t('admin.accounts.imageQuota.pool.nextReset', {
    time: formatImageQuotaClock(at, nowDate.value),
    duration: t(duration.key, duration.params ?? {})
  })
})
</script>
