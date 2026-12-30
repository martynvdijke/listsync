<template>
  <SettingsSection
    title="IMDb Browser"
    description="Optional browser fallback for IMDb list requests"
    :icon="MonitorSmartphoneIcon"
  >
    <template #actions>
      <Badge variant="default" size="sm">Optional</Badge>
    </template>

    <Input
      :model-value="modelValue.wsUrl"
      label="IMDb Browser WebSocket"
      type="url"
      inputmode="url"
      placeholder="ws://sockpuppetbrowser:3000/"
      :icon="RadioIcon"
      clearable
      :error="error"
      helper-text="Point this at a Chrome DevTools Protocol (CDP) browser such as sockpuppetbrowser. ListSync only uses it when IMDb blocks direct requests. Leave empty to use the IMDB_BROWSER_WS environment variable, if set."
      @update:model-value="onUpdate"
    />
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  MonitorSmartphone as MonitorSmartphoneIcon,
  Radio as RadioIcon,
} from 'lucide-vue-next'

interface ImdbBrowserSettings {
  wsUrl: string
}

interface Props {
  modelValue: ImdbBrowserSettings
  error?: string
}

const props = defineProps<Props>()

const emit = defineEmits<{
  'update:modelValue': [value: ImdbBrowserSettings]
}>()

const onUpdate = (value: string | number) => {
  emit('update:modelValue', { ...props.modelValue, wsUrl: String(value) })
}
</script>
