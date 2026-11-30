<template>
  <section class="card space-y-4 p-5" aria-labelledby="image-backend-health-title" data-testid="image-backend-health">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 id="image-backend-health-title" class="font-semibold">{{ t('imageBackendHealth.title') }}</h2>
        <p class="mt-1 text-sm text-gray-500">{{ t('imageBackendHealth.description') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <label class="text-sm text-gray-500" for="image-backend-health-window">{{ t('imageBackendHealth.window') }}</label>
        <select id="image-backend-health-window" v-model="window" class="input w-auto text-sm" @change="load">
          <option value="1h">1h</option>
          <option value="24h">24h</option>
          <option value="7d">7d</option>
        </select>
        <button type="button" class="btn btn-secondary" :disabled="loading" @click="load">{{ t('imageBackendHealth.refresh') }}</button>
      </div>
    </div>

    <p v-if="error" role="alert" class="rounded-lg bg-red-50 p-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">{{ error }}</p>
    <p v-else-if="loading && !items.length" class="text-sm text-gray-500">{{ t('imageBackendHealth.loading') }}</p>
    <p v-else-if="!items.length" class="text-sm text-gray-500">{{ t('imageBackendHealth.empty') }}</p>

    <div v-else class="overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="border-b border-gray-200 text-left text-gray-500 dark:border-dark-700">
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.backend') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.successRate') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.requests') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.images') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.failures') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.failedAccounts') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.p95') }}</th>
            <th class="py-2 pr-3 font-medium">{{ t('imageBackendHealth.remaining') }}</th>
            <th class="py-2 font-medium">{{ t('imageBackendHealth.exhausted') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in items" :key="item.backend_id" class="border-b border-gray-100 dark:border-dark-700">
            <td class="py-2 pr-3 font-mono text-xs">{{ item.backend_id }}</td>
            <td class="py-2 pr-3">{{ formatPercent(item.success_rate) }}</td>
            <td class="py-2 pr-3">{{ item.requests }}</td>
            <td class="py-2 pr-3">{{ item.images }}</td>
            <td class="py-2 pr-3">{{ item.failures }}</td>
            <td class="py-2 pr-3">{{ item.failed_accounts }}</td>
            <td class="py-2 pr-3">{{ formatMs(item.duration_p95_ms) }}</td>
            <td class="py-2 pr-3">{{ item.remaining_total }}</td>
            <td class="py-2">{{ item.exhausted_accounts }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getImageBackendHealth, type ImageBackendHealthItem } from '@/api/admin/ops'

const { t } = useI18n()
const window = ref<'1h' | '24h' | '7d'>('24h')
const items = ref<ImageBackendHealthItem[]>([])
const loading = ref(false)
const error = ref('')

function formatPercent(rate: number): string {
  return `${(rate * 100).toFixed(1)}%`
}

function formatMs(ms: number): string {
  if (!ms) return '-'
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const data = await getImageBackendHealth(window.value)
    items.value = data.items ?? []
  } catch {
    error.value = t('imageBackendHealth.loadFailed')
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>
