<template>
  <div class="space-y-6">
    <PageHeader
      title="Activity"
      description="Recent activity, processed items, requests, successes, and failures."
    >
      <template #actions>
        <Button
          variant="secondary"
          :icon="RefreshIcon"
          :loading="isRefreshing"
          @click="handleRefresh"
        >
          Refresh
        </Button>
      </template>
    </PageHeader>

    <HistoryTabs
      :active-tab="activeTab"
      :counts="tabCounts"
      @update:active-tab="activeTab = $event as ActivityTab"
    />

    <div class="min-h-[400px]">
      <ActivityList v-if="activeTab === 'recent'" :key="refreshKey" />
      <ProcessedItems v-else-if="activeTab === 'processed'" :key="refreshKey" />
      <RequestedItems v-else-if="activeTab === 'requested'" :key="refreshKey" />
      <SuccessItems v-else-if="activeTab === 'success'" :key="refreshKey" />
      <FailedItems v-else-if="activeTab === 'failed'" :key="refreshKey" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { RefreshCw as RefreshIcon } from 'lucide-vue-next'

type ActivityTab = 'recent' | 'processed' | 'requested' | 'success' | 'failed'

useHead({
  title: 'Activity',
})

const route = useRoute()
const router = useRouter()

const validTabs: ActivityTab[] = ['recent', 'processed', 'requested', 'success', 'failed']

const resolveTab = (value: unknown): ActivityTab => {
  const candidate = Array.isArray(value) ? value[0] : value
  return typeof candidate === 'string' && validTabs.includes(candidate as ActivityTab)
    ? candidate as ActivityTab
    : 'recent'
}

const activeTab = ref<ActivityTab>(resolveTab(route.query.tab))
const isRefreshing = ref(false)
const refreshKey = ref(0)

watch(activeTab, (tab) => {
  if (route.query.tab === tab) return
  router.replace({ query: { ...route.query, tab } })
})

watch(() => route.query.tab, (tab) => {
  const resolved = resolveTab(tab)
  if (resolved !== activeTab.value) {
    activeTab.value = resolved
  }
})

const tabCounts = ref({
  recent: 0,
  processed: 0,
  requested: 0,
  success: 0,
  failed: 0,
})

const fetchTabCounts = async () => {
  try {
    const [stats, recentActivity]: any[] = await Promise.all([
      $fetch('/api/stats/sync').catch(() => null),
      $fetch('/api/activity/recent?limit=1').catch(() => null),
    ])

    if (stats) {
      tabCounts.value = {
        recent: recentActivity?.total_items || 0,
        processed: stats.total_processed || 0,
        requested: stats.total_requested || 0,
        success: stats.successful_items || 0,
        failed: stats.total_errors || 0,
      }
    }
  } catch (error) {
    console.error('Error fetching tab counts:', error)
  }
}

const handleRefresh = async () => {
  isRefreshing.value = true
  refreshKey.value++
  await fetchTabCounts()
  setTimeout(() => {
    isRefreshing.value = false
  }, 400)
}

onMounted(() => {
  if (route.query.tab && route.query.tab !== activeTab.value) {
    router.replace({ query: { ...route.query, tab: activeTab.value } })
  }
  fetchTabCounts()
})
</script>
