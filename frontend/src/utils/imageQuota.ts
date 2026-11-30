import type { AccountImageQuotaState, ImageQuotaConfidence, ImageQuotaPoolSummary } from '@/types'

export const CHATGPT_WEB_IMAGE_BACKEND = 'chatgpt_web'

export interface I18nText {
  key: string
  params?: Record<string, string | number>
}

const MINUTE_MS = 60_000
const HOUR_MS = 60 * MINUTE_MS
const DAY_MS = 24 * HOUR_MS

const pad2 = (value: number) => String(value).padStart(2, '0')

// 向下取整到分钟，与 UsageProgressBar 的倒计时口径一致。
export function formatImageQuotaDuration(ms: number): I18nText {
  if (ms < MINUTE_MS) return { key: 'admin.accounts.imageQuota.duration.lessThanMinute' }
  const days = Math.floor(ms / DAY_MS)
  const hours = Math.floor((ms % DAY_MS) / HOUR_MS)
  const minutes = Math.floor((ms % HOUR_MS) / MINUTE_MS)
  if (days > 0) return { key: 'admin.accounts.imageQuota.duration.daysHours', params: { days, hours } }
  if (hours > 0) return { key: 'admin.accounts.imageQuota.duration.hoursMinutes', params: { hours, minutes } }
  return { key: 'admin.accounts.imageQuota.duration.minutes', params: { minutes } }
}

// 24 小时以内只给 HH:MM；更远的带上日期，免得「00:37」被读成别的哪天。
export function formatImageQuotaClock(at: Date, now: Date): string {
  const clock = `${pad2(at.getHours())}:${pad2(at.getMinutes())}`
  if (Math.abs(at.getTime() - now.getTime()) < DAY_MS) return clock
  return `${pad2(at.getMonth() + 1)}-${pad2(at.getDate())} ${clock}`
}

// 恢复时刻不是上游直接给的（estimated / stale / 缺失）时返回 tooltip 的 key；权威值返回 null。
export function imageQuotaConfidenceHintKey(confidence: ImageQuotaConfidence | null | undefined): string | null {
  if (confidence === 'authoritative') return null
  if (confidence === 'stale') return 'admin.accounts.imageQuota.staleHint'
  return 'admin.accounts.imageQuota.estimatedHint'
}

export interface ImageQuotaStatusMeta {
  labelKey: string
  pillClass: string
}

const PILL_CLASS = {
  ok: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300',
  warn: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300',
  hold: 'bg-orange-100 text-orange-700 dark:bg-orange-900/40 dark:text-orange-300',
  bad: 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300',
  muted: 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
} as const

// disabled 只按账号 status 区分 error / disabled：error 的来路不止 401，
// 没有结构化字段能证明是令牌失效，所以只说「账号异常」。
// 非 error 一律按「运维主动停用」处理，所以这里是 else 分支而非逐值枚举。
export function imageQuotaStatusMeta(
  state: Pick<AccountImageQuotaState, 'availability' | 'disabled_reason'>
): ImageQuotaStatusMeta {
  switch (state.availability) {
    case 'available':
      return { labelKey: 'admin.accounts.imageQuota.status.available', pillClass: PILL_CLASS.ok }
    case 'cooling':
      return { labelKey: 'admin.accounts.imageQuota.status.cooling', pillClass: PILL_CLASS.warn }
    case 'blocked':
      return { labelKey: 'admin.accounts.imageQuota.status.blocked', pillClass: PILL_CLASS.hold }
    case 'disabled':
      return state.disabled_reason === 'error'
        ? { labelKey: 'admin.accounts.imageQuota.status.accountError', pillClass: PILL_CLASS.bad }
        : { labelKey: 'admin.accounts.imageQuota.status.inactive', pillClass: PILL_CLASS.muted }
  }
}

export interface ImageQuotaTimeLine {
  key: string
  // 非权威的恢复时刻带 ~ 前缀
  time?: string
  duration?: I18nText
  hintKey: string | null
}

// 单元格第二行：cooling 显示恢复时刻与倒计时；available 显示本窗口起点，从未观测过则如实说明。
export function imageQuotaTimeLine(
  state: Pick<AccountImageQuotaState, 'availability' | 'used' | 'resets_at' | 'window_started_at' | 'confidence'>,
  now: Date
): ImageQuotaTimeLine | null {
  if (state.availability === 'cooling') {
    if (!state.resets_at) return null
    const resetsAt = new Date(state.resets_at)
    const hintKey = imageQuotaConfidenceHintKey(state.confidence)
    const time = `${hintKey ? '~' : ''}${formatImageQuotaClock(resetsAt, now)}`
    const remainingMs = resetsAt.getTime() - now.getTime()
    // 恢复时刻已过但仍是 cooling：数据还没刷新，不能说「现在可用」。
    if (remainingMs <= 0) return { key: 'admin.accounts.imageQuota.resetPending', time, hintKey }
    return { key: 'admin.accounts.imageQuota.resetsIn', time, duration: formatImageQuotaDuration(remainingMs), hintKey }
  }
  if (state.availability === 'available') {
    if (state.window_started_at) {
      return {
        key: 'admin.accounts.imageQuota.windowSince',
        time: formatImageQuotaClock(new Date(state.window_started_at), now),
        hintKey: null
      }
    }
    if (state.used == null && !state.resets_at) {
      return { key: 'admin.accounts.imageQuota.neverObserved', hintKey: null }
    }
  }
  return null
}

export interface ImageQuotaRecoveryBar {
  isNow: boolean
  time: string
  cumulative: number
  // 仅用作条形宽度，从不以百分比文字展示
  widthPercent: number
}

// 分母是 available + cooling：会自己恢复的真实账号数，不是编出来的额度上限。
// 后端约定 recovery 第一个点就是「现在」。
export function buildImageQuotaRecoveryBars(summary: ImageQuotaPoolSummary, now: Date): ImageQuotaRecoveryBar[] {
  const recoverablePool = summary.available + summary.cooling
  return (summary.recovery ?? []).map((point, index) => ({
    isNow: index === 0,
    time: formatImageQuotaClock(new Date(point.at), now),
    cumulative: point.cumulative,
    widthPercent: recoverablePool > 0 ? Math.min(100, Math.max(0, (point.cumulative / recoverablePool) * 100)) : 0
  }))
}
