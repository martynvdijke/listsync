<template>
  <div class="glass-card rounded-xl border border-purple-500/20 p-1.5">
    <div role="tablist" aria-label="Activity views" class="flex items-center gap-1 overflow-x-auto">
      <button
        v-for="tab in tabs"
        :id="`history-tab-${tab.id}`"
        :key="tab.id"
        type="button"
        role="tab"
        :aria-selected="activeTab === tab.id"
        :tabindex="activeTab === tab.id ? 0 : -1"
        class="flex flex-shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border px-3 py-2 text-sm font-medium transition-colors"
        :class="activeTab === tab.id
          ? 'border-purple-500/30 bg-purple-600/20 text-purple-200'
          : 'border-transparent text-muted-foreground hover:bg-purple-500/10 hover:text-purple-200'"
        @click="$emit('update:active-tab', tab.id)"
        @keydown="handleKeydown($event, tab.id)"
      >
        <component :is="tab.icon" class="h-4 w-4 flex-shrink-0" />
        <span>{{ tab.label }}</span>
        <span
          v-if="counts[tab.id] !== undefined"
          class="ml-0.5 rounded-full px-1.5 py-0.5 text-[10px] font-semibold tabular-nums"
          :class="activeTab === tab.id ? 'bg-purple-500/30 text-purple-100' : 'bg-white/5 text-muted-foreground'"
        >
          {{ formatCount(counts[tab.id]) }}
        </span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  Activity as ActivityIcon,
  Database as DatabaseIcon,
  Send as SendIcon,
  CheckCircle as CheckCircleIcon,
  XCircle as XCircleIcon,
} from 'lucide-vue-next'

interface Props {
  activeTab: string
  counts?: Record<string, number>
}

withDefaults(defineProps<Props>(), {
  counts: () => ({}),
})

const emit = defineEmits<{
  'update:active-tab': [tab: string]
}>()

const tabs = [
  { id: 'recent', label: 'Recent', icon: ActivityIcon },
  { id: 'processed', label: 'Processed', icon: DatabaseIcon },
  { id: 'requested', label: 'Requested', icon: SendIcon },
  { id: 'success', label: 'Successful', icon: CheckCircleIcon },
  { id: 'failed', label: 'Failed', icon: XCircleIcon },
]

const tabIds = tabs.map(tab => tab.id)

const handleKeydown = (event: KeyboardEvent, currentId: string) => {
  const currentIndex = tabIds.indexOf(currentId)
  if (currentIndex === -1) return

  let nextIndex: number | null = null
  if (event.key === 'ArrowRight') nextIndex = (currentIndex + 1) % tabIds.length
  else if (event.key === 'ArrowLeft') nextIndex = (currentIndex - 1 + tabIds.length) % tabIds.length
  else if (event.key === 'Home') nextIndex = 0
  else if (event.key === 'End') nextIndex = tabIds.length - 1
  if (nextIndex === null) return

  event.preventDefault()
  const nextId = tabIds[nextIndex]
  emit('update:active-tab', nextId)
  nextTick(() => {
    document.getElementById(`history-tab-${nextId}`)?.focus()
  })
}

const formatCount = (count: number) => {
  if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`
  if (count >= 1000) return `${(count / 1000).toFixed(1)}K`
  return count.toString()
}
</script>
