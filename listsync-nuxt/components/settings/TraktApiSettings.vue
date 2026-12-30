<template>
  <SettingsSection
    title="Trakt API"
    description="Used to resolve titles to TMDB IDs for accurate matching"
    :icon="KeyIcon"
  >
    <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
      <div class="md:col-span-2">
        <Input
          :model-value="modelValue.clientId"
          label="Trakt Client ID"
          placeholder="Enter your Trakt Client ID"
          :icon="KeyIcon"
          required
          :error="errors?.trakt_client_id"
          @update:model-value="updateField('clientId', $event)"
        />
        <p class="mt-1.5 text-xs sm:text-sm text-muted-foreground">
          Create an application at
          <a
            href="https://trakt.tv/oauth/applications"
            target="_blank"
            rel="noopener noreferrer"
            class="text-purple-300 underline hover:text-purple-200"
          >trakt.tv/oauth/applications</a>
          and paste the Client ID (not the Client Secret). Leave a masked value unchanged to keep the current ID.
        </p>
      </div>

      <div>
        <Input
          :model-value="modelValue.specialItemsLimit"
          label="Special list items limit"
          type="number"
          :min="1"
          :max="100"
          step="1"
          inputmode="numeric"
          placeholder="20"
          :icon="HashIcon"
          :error="errors?.trakt_special_items_limit"
          helper-text="Maximum items fetched from special lists (1–100)"
          @update:model-value="updateField('specialItemsLimit', $event)"
        />
      </div>
    </div>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Key as KeyIcon,
  Hash as HashIcon,
} from 'lucide-vue-next'

interface TraktApiSettings {
  clientId: string
  specialItemsLimit: number
}

interface Props {
  modelValue: TraktApiSettings
  errors?: Record<string, string>
}

const props = defineProps<Props>()

const emit = defineEmits<{
  'update:modelValue': [value: TraktApiSettings]
}>()

const updateField = (key: keyof TraktApiSettings, value: string | number) => {
  const nextValue = key === 'specialItemsLimit'
    ? (String(value) === '' ? '' : Number(value))
    : value
  emit('update:modelValue', { ...props.modelValue, [key]: nextValue } as TraktApiSettings)
}
</script>
