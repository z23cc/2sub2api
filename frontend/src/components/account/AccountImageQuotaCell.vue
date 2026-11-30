<template>
  <div class="min-w-[140px]">
    <div v-if="loading && !state" class="space-y-1" data-testid="image-quota-loading">
      <div class="flex items-center gap-1.5">
        <div class="h-3 w-14 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
      </div>
      <div class="h-3 w-28 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
    </div>

    <div v-else-if="error && !state" class="text-xs text-red-500">
      {{ t('admin.accounts.imageQuota.loadFailed') }}
    </div>

    <div v-else-if="state && meta" class="space-y-0.5" data-testid="image-quota-cell">
      <div class="flex flex-wrap items-center gap-1.5">
        <span v-if="state.used != null" class="text-xs font-medium text-gray-700 dark:text-gray-200">
          {{ t('admin.accounts.imageQuota.used', { count: state.used }) }}
        </span>
        <span
          :class="['rounded px-1.5 py-0.5 text-[10px] font-medium', meta.pillClass]"
          :title="state.last_error_code ? t('admin.accounts.imageQuota.lastErrorCode', { code: state.last_error_code }) : undefined"
          data-testid="image-quota-status"
        >
          {{ t(meta.labelKey) }}
        </span>
      </div>

      <div
        v-if="state.availability === 'disabled' && state.disabled_reason === 'error' && state.error_message"
        class="max-w-[220px] truncate text-[11px] text-red-600 dark:text-red-400"
        :title="state.error_message"
      >
        {{ state.error_message }}
      </div>
      <div
        v-else-if="state.availability === 'blocked' && blockedUntil"
        class="text-[11px] text-gray-500 dark:text-gray-400"
      >
        {{ t('admin.accounts.imageQuota.blockedUntil', { time: blockedUntil }) }}
      </div>
      <div
        v-else-if="timeLine"
        :class="[
          'w-fit text-[11px] text-gray-500 dark:text-gray-400',
          timeLine.hintKey ? 'cursor-help border-b border-dotted border-gray-400 dark:border-gray-500' : ''
        ]"
        :title="timeLine.hintKey ? t(timeLine.hintKey) : undefined"
        data-testid="image-quota-time"
      >
        {{ timeLineText }}
      </div>
    </div>

    <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccountImageQuotaState, AccountListItem } from '@/types'
import { formatImageQuotaClock, imageQuotaStatusMeta, imageQuotaTimeLine } from '@/utils/imageQuota'

type RequestImageQuota = (account: AccountListItem, options?: { force?: boolean }) => void

const props = withDefaults(
  defineProps<{
    account: AccountListItem
    // 不在后端返回的 map 里（该后端不服务这个账号）或尚未加载时为 null
    state?: AccountImageQuotaState | null
    loading?: boolean
    error?: boolean
    now: number
    manualRefreshToken?: number
    requestImageQuota?: RequestImageQuota | null
  }>(),
  {
    state: null,
    loading: false,
    error: false,
    manualRefreshToken: 0,
    requestImageQuota: null
  }
)

const { t } = useI18n()

const nowDate = computed(() => new Date(props.now))
const meta = computed(() => (props.state ? imageQuotaStatusMeta(props.state) : null))
const timeLine = computed(() => (props.state ? imageQuotaTimeLine(props.state, nowDate.value) : null))
const timeLineText = computed(() => {
  const line = timeLine.value
  if (!line) return ''
  return t(line.key, {
    time: line.time ?? '',
    duration: line.duration ? t(line.duration.key, line.duration.params ?? {}) : ''
  })
})
const blockedUntil = computed(() => {
  const until = props.account.temp_unschedulable_until
  return until ? formatImageQuotaClock(new Date(until), nowDate.value) : null
})

const request = (options?: { force?: boolean }) => props.requestImageQuota?.(props.account, options)

onMounted(() => request())
watch(() => props.account.id, () => request())
watch(
  () => props.manualRefreshToken,
  (next, prev) => {
    if (next !== prev) request({ force: true })
  }
)
</script>
