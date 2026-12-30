<template>
  <SettingsSection
    title="Sync Schedule"
    description="How often ListSync runs and whether it runs on its own"
    :icon="RefreshIcon"
  >
    <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
      <div>
        <Input
          :model-value="localValue.interval"
          label="Sync interval (hours)"
          type="number"
          :min="1"
          :max="168"
          step="1"
          inputmode="numeric"
          placeholder="24"
          :icon="ClockIcon"
          required
          :error="errors?.sync_interval"
          helper-text="Stored in the database. Changes take effect immediately."
          @update:model-value="updateField('interval', $event)"
        />
      </div>

      <div>
        <Select
          :model-value="localValue.timezone"
          label="Timezone"
          :options="timezoneOptions"
          :error="errors?.timezone"
          helper-text="Used for scheduling and timestamps"
          @update:model-value="updateField('timezone', $event)"
        />
      </div>

      <div class="md:col-span-2">
        <p class="mb-2 text-sm font-medium text-foreground">Automated Sync</p>
        <ToggleSwitch
          :model-value="localValue.automatedMode"
          aria-label="Run sync automatically"
          :label="localValue.automatedMode ? 'Sync runs automatically' : 'Manual sync only'"
          @update:model-value="updateField('automatedMode', $event)"
        />
        <p class="mt-1.5 text-xs sm:text-sm text-muted-foreground">
          When enabled, sync runs at the interval above. When disabled, you can still start a sync from the Sync page.
        </p>
      </div>
    </div>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  RefreshCw as RefreshIcon,
  Clock as ClockIcon,
} from 'lucide-vue-next'

interface SyncSettings {
  interval: number
  automatedMode: boolean
  timezone: string
}

interface Props {
  modelValue: SyncSettings
  errors?: Record<string, string>
}

const props = defineProps<Props>()

const emit = defineEmits<{
  'update:modelValue': [value: SyncSettings]
}>()

const localValue = ref({ ...props.modelValue })

const fallbackTimezones = [
  { label: 'UTC', value: 'UTC' },
  { label: 'America/New_York', value: 'America/New_York' },
  { label: 'America/Chicago', value: 'America/Chicago' },
  { label: 'America/Denver', value: 'America/Denver' },
  { label: 'America/Los_Angeles', value: 'America/Los_Angeles' },
  { label: 'Europe/London', value: 'Europe/London' },
  { label: 'Europe/Amsterdam', value: 'Europe/Amsterdam' },
  { label: 'Europe/Paris', value: 'Europe/Paris' },
  { label: 'Asia/Tokyo', value: 'Asia/Tokyo' },
  { label: 'Australia/Sydney', value: 'Australia/Sydney' },
]

const supportedTimezones = ref<Array<{ label: string; value: string }>>([])

const loadTimezones = () => {
  const intl = Intl as typeof Intl & { supportedValuesOf?: (key: string) => string[] }
  if (typeof intl.supportedValuesOf === 'function') {
    try {
      const zones = intl.supportedValuesOf('timeZone')
      if (Array.isArray(zones) && zones.length > 0) {
        supportedTimezones.value = zones.map(zone => ({ label: zone, value: zone }))
        return
      }
    } catch {
      // Fall through to the short list.
    }
  }
  supportedTimezones.value = fallbackTimezones
}

const timezoneOptions = computed(() => {
  const zones = supportedTimezones.value.length ? supportedTimezones.value : fallbackTimezones
  const options = zones.map(tz => ({ label: tz.label, value: tz.value }))

  // Always keep the currently selected value selectable, even if the browser list is incomplete.
  if (localValue.value.timezone && !options.some(option => option.value === localValue.value.timezone)) {
    options.unshift({ label: localValue.value.timezone, value: localValue.value.timezone })
  }

  return options
})

watch(
  () => props.modelValue,
  (newValue) => {
    localValue.value = { ...newValue }
  },
  { deep: true }
)

const updateField = (key: keyof SyncSettings, value: string | number | boolean) => {
  let nextValue: string | number | boolean = value
  if (key === 'interval') {
    const raw = String(value)
    nextValue = raw === '' ? '' : Number(raw)
  }
  localValue.value = { ...localValue.value, [key]: nextValue } as SyncSettings
  emit('update:modelValue', { ...localValue.value })
}

onMounted(loadTimezones)
</script>
