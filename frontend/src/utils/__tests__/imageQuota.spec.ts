import { describe, expect, it } from 'vitest'
import type { AccountImageQuotaState, ImageQuotaPoolSummary } from '@/types'
import {
  buildImageQuotaRecoveryBars,
  formatImageQuotaClock,
  formatImageQuotaDuration,
  imageQuotaConfidenceHintKey,
  imageQuotaStatusMeta,
  imageQuotaTimeLine
} from '../imageQuota'

const keyPrefix = 'admin.accounts.imageQuota'
const minute = 60_000
const hour = 60 * minute
const day = 24 * hour
const now = new Date(2026, 10, 30, 20, 38)
const nextReset = new Date(2026, 11, 1, 0, 37)

describe('formatImageQuotaDuration', () => {
  it.each([
    { ms: 59_999, key: 'lessThanMinute' },
    { ms: 60_000, key: 'minutes', params: { minutes: 1 } },
    { ms: 59 * minute + 59_000, key: 'minutes', params: { minutes: 59 } },
    { ms: hour, key: 'hoursMinutes', params: { hours: 1, minutes: 0 } },
    { ms: 3 * hour + 59 * minute, key: 'hoursMinutes', params: { hours: 3, minutes: 59 } },
    { ms: 23 * hour + 59 * minute, key: 'hoursMinutes', params: { hours: 23, minutes: 59 } },
    { ms: day, key: 'daysHours', params: { days: 1, hours: 0 } },
    { ms: day + 3 * hour, key: 'daysHours', params: { days: 1, hours: 3 } }
  ])('formats $ms ms as $key', ({ ms, key, params }) => {
    expect(formatImageQuotaDuration(ms)).toStrictEqual({
      key: `${keyPrefix}.duration.${key}`,
      ...(params && { params })
    })
  })
})

describe('formatImageQuotaClock', () => {
  it.each([
    { at: nextReset, expected: '00:37' },
    { at: new Date(2026, 10, 30, 7, 4), expected: '07:04' },
    { at: new Date(2026, 11, 1, 20, 37, 59, 999), expected: '20:37' },
    { at: new Date(2026, 11, 1, 20, 38), expected: '12-01 20:38' },
    { at: new Date(2026, 10, 29, 20, 38), expected: '11-29 20:38' }
  ])('formats the local clock as $expected', ({ at, expected }) => {
    expect(formatImageQuotaClock(at, now)).toBe(expected)
  })
})

describe('imageQuotaConfidenceHintKey', () => {
  it.each([
    ['authoritative', null],
    ['stale', `${keyPrefix}.staleHint`],
    ['estimated', `${keyPrefix}.estimatedHint`],
    [null, `${keyPrefix}.estimatedHint`],
    [undefined, `${keyPrefix}.estimatedHint`]
  ] as const)('maps %s to %s', (confidence, expected) => {
    expect(imageQuotaConfidenceHintKey(confidence)).toBe(expected)
  })
})

describe('imageQuotaStatusMeta', () => {
  it.each([
    { state: { availability: 'available' }, label: 'available', color: 'emerald' },
    { state: { availability: 'cooling' }, label: 'cooling', color: 'amber' },
    { state: { availability: 'blocked' }, label: 'blocked', color: 'orange' },
    { state: { availability: 'disabled', disabled_reason: 'error' }, label: 'accountError', color: 'red' },
    // 运维主动停用的账号，status 是 disabled（domain/constants.go），不是 inactive
    { state: { availability: 'disabled', disabled_reason: 'disabled' }, label: 'inactive', color: 'gray' },
    { state: { availability: 'disabled', disabled_reason: null }, label: 'inactive', color: 'gray' },
    { state: { availability: 'disabled' }, label: 'inactive', color: 'gray' }
  ] as const)('uses the $color pill with the $label label', ({ state, label, color }) => {
    const meta = imageQuotaStatusMeta(state)

    expect(meta.labelKey).toBe(`${keyPrefix}.status.${label}`)
    expect(meta.labelKey).not.toMatch(/token|令牌失效/i)
    expect(meta.pillClass.split(' ')).toContain(`bg-${color}-100`)
  })
})

describe('imageQuotaTimeLine', () => {
  it.each([
    { confidence: 'authoritative', time: '00:37', hintKey: null },
    { confidence: 'estimated', time: '~00:37', hintKey: `${keyPrefix}.estimatedHint` },
    { confidence: 'stale', time: '~00:37', hintKey: `${keyPrefix}.staleHint` }
  ] as const)('shows a future reset with $confidence confidence', ({ confidence, time, hintKey }) => {
    expect(imageQuotaTimeLine({
      availability: 'cooling',
      resets_at: nextReset.toISOString(),
      confidence
    }, now)).toStrictEqual({
      key: `${keyPrefix}.resetsIn`,
      time,
      duration: { key: `${keyPrefix}.duration.hoursMinutes`, params: { hours: 3, minutes: 59 } },
      hintKey
    })
  })

  it.each([
    { at: new Date(2026, 10, 30, 20, 37), time: '20:37' },
    { at: now, time: '20:38' }
  ])('shows a pending reset at $time while still cooling', ({ at, time }) => {
    expect(imageQuotaTimeLine({
      availability: 'cooling',
      resets_at: at.toISOString(),
      confidence: 'authoritative'
    }, now)).toStrictEqual({ key: `${keyPrefix}.resetPending`, time, hintKey: null })
  })

  it('shows the start of an available account’s window', () => {
    expect(imageQuotaTimeLine({
      availability: 'available',
      used: 2,
      window_started_at: new Date(2026, 10, 30, 7, 4).toISOString()
    }, now)).toStrictEqual({ key: `${keyPrefix}.windowSince`, time: '07:04', hintKey: null })
  })

  it('shows never observed when an available account lacks both usage and a reset', () => {
    expect(imageQuotaTimeLine({ availability: 'available' }, now))
      .toStrictEqual({ key: `${keyPrefix}.neverObserved`, hintKey: null })
  })

  const statesWithoutTimeLine = [
    { availability: 'cooling' },
    { availability: 'available', used: 0 },
    { availability: 'available', resets_at: nextReset.toISOString() },
    { availability: 'disabled', resets_at: nextReset.toISOString() },
    { availability: 'blocked', resets_at: nextReset.toISOString() }
  ] satisfies Partial<AccountImageQuotaState>[]

  it.each(statesWithoutTimeLine)('omits the timeline for %j', (state) => {
    expect(imageQuotaTimeLine(state, now)).toBeNull()
  })
})

describe('buildImageQuotaRecoveryBars', () => {
  const summary: ImageQuotaPoolSummary = {
    backend_id: 'chatgpt_web',
    available: 0,
    cooling: 109,
    disabled: 8,
    blocked: 3,
    total: 120,
    recovery: [
      { at: now.toISOString(), cumulative: 0 },
      { at: nextReset.toISOString(), cumulative: 5 }
    ]
  }

  it('marks only the first bar as now and scales to the recoverable pool', () => {
    const bars = buildImageQuotaRecoveryBars(summary, now)

    expect(bars).toStrictEqual([
      { isNow: true, time: '20:38', cumulative: 0, widthPercent: 0 },
      { isNow: false, time: '00:37', cumulative: 5, widthPercent: expect.closeTo(4.587, 3) }
    ])
  })

  it('includes both available and cooling accounts in the denominator', () => {
    const bars = buildImageQuotaRecoveryBars({
      ...summary,
      available: 2,
      cooling: 8,
      total: 21,
      recovery: [{ at: now.toISOString(), cumulative: 2 }]
    }, now)

    expect(bars[0].widthPercent).toBe(20)
  })

  it.each([
    { cooling: 4, cumulative: 5, widthPercent: 100 },
    { cooling: 4, cumulative: -1, widthPercent: 0 },
    { cooling: 0, cumulative: 5, widthPercent: 0 }
  ])('uses width $widthPercent for $cumulative cumulative and $cooling cooling', ({ cooling, cumulative, widthPercent }) => {
    const bars = buildImageQuotaRecoveryBars({
      ...summary,
      cooling,
      total: cooling + summary.disabled + summary.blocked,
      recovery: [{ at: now.toISOString(), cumulative }]
    }, now)

    expect(bars[0].widthPercent).toBe(widthPercent)
  })

  it('returns no bars when recovery is empty', () => {
    expect(buildImageQuotaRecoveryBars({ ...summary, recovery: [] }, now)).toStrictEqual([])
  })

  it('returns no bars when a response omits recovery', () => {
    const { recovery: _recovery, ...summaryWithoutRecovery } = summary

    // @ts-expect-error An incomplete response can omit the required recovery field at runtime.
    expect(buildImageQuotaRecoveryBars(summaryWithoutRecovery, now)).toStrictEqual([])
  })
})
