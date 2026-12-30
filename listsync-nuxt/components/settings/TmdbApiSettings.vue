<template>
  <SettingsSection
    title="TMDB API"
    description="Optional lookup service that is faster and more reliable than scraping"
    :icon="FilmIcon"
  >
    <template #actions>
      <Badge variant="default" size="sm">Optional</Badge>
    </template>

    <Input
      :model-value="modelValue.apiKey"
      label="TMDB API Key or Read Access Token"
      type="password"
      placeholder="Enter a TMDB v3 API key or v4 read access token"
      :icon="KeyIcon"
      :error="errors?.tmdb_key"
      @update:model-value="updateField('apiKey', $event)"
    />
    <p class="text-xs sm:text-sm text-muted-foreground">
      Use a v3 API key or a v4 Read Access Token from
      <a
        href="https://www.themoviedb.org/settings/api"
        target="_blank"
        rel="noopener noreferrer"
        class="text-purple-300 underline hover:text-purple-200"
      >themoviedb.org/settings/api</a>.
      Leave a masked value unchanged to keep the current credential.
    </p>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Key as KeyIcon,
  Film as FilmIcon,
} from 'lucide-vue-next'

interface TmdbApiSettings {
  apiKey: string
}

interface Props {
  modelValue: TmdbApiSettings
  errors?: Record<string, string>
}

const props = defineProps<Props>()

const emit = defineEmits<{
  'update:modelValue': [value: TmdbApiSettings]
}>()

const updateField = (key: keyof TmdbApiSettings, value: string | number) => {
  emit('update:modelValue', { ...props.modelValue, [key]: value } as TmdbApiSettings)
}
</script>
