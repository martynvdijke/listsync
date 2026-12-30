<template>
  <SettingsSection
    title="Gotify Notifications"
    description="Send a sync summary to your Gotify server"
    :icon="BellIcon"
  >
    <template #actions>
      <Button
        variant="secondary"
        size="sm"
        :loading="testing"
        :disabled="testing"
        @click="$emit('test-gotify')"
      >
        <SendIcon v-if="!testing" class="w-4 h-4 mr-2" />
        Send Test
      </Button>
    </template>

    <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
      <div class="md:col-span-2">
        <Input
          :model-value="modelValue.gotifyUrl"
          label="Gotify Server URL"
          type="url"
          placeholder="https://gotify.example.com"
          :icon="ServerIcon"
          :error="errors?.gotify_url"
          helper-text="Base URL of your self-hosted Gotify server"
          @update:model-value="updateField('gotifyUrl', $event)"
        />
      </div>

      <div class="md:col-span-2">
        <Input
          :model-value="modelValue.gotifyToken"
          label="Gotify App Token"
          type="password"
          placeholder="••••••••••••••••"
          :icon="KeyRoundIcon"
          :error="errors?.gotify_token"
          helper-text="Create an application token in your Gotify dashboard under Apps. Leave a masked value unchanged to keep the current token."
          @update:model-value="updateField('gotifyToken', $event)"
        />
      </div>

      <div class="md:col-span-2">
        <p class="mb-2 text-sm font-medium text-foreground">Gotify Notifications</p>
        <ToggleSwitch
          :model-value="modelValue.gotifyEnabled"
          aria-label="Enable Gotify notifications"
          :label="modelValue.gotifyEnabled ? 'Enabled' : 'Disabled'"
          @update:model-value="updateField('gotifyEnabled', $event)"
        />
        <p class="mt-1.5 text-xs sm:text-sm text-muted-foreground">
          Send a summary after each sync completes
        </p>
      </div>
    </div>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Bell as BellIcon,
  Send as SendIcon,
  KeyRound as KeyRoundIcon,
  Server as ServerIcon,
} from 'lucide-vue-next'

interface NotificationSettings {
  gotifyUrl: string
  gotifyToken: string
  gotifyEnabled: boolean
}

interface Props {
  modelValue: NotificationSettings
  testing?: boolean
  errors?: Record<string, string>
}

const props = withDefaults(defineProps<Props>(), {
  testing: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: NotificationSettings]
  'test-gotify': []
}>()

const updateField = (key: keyof NotificationSettings, value: string | number | boolean) => {
  emit('update:modelValue', { ...props.modelValue, [key]: value } as NotificationSettings)
}
</script>
