<template>
  <SettingsSection
    title="Seerr Connection"
    description="Seerr instance used to submit requests. Connection tests use the saved settings."
    :icon="ServerIcon"
  >
    <template #actions>
      <Button
        variant="secondary"
        size="sm"
        :loading="testing"
        :disabled="testing"
        @click="$emit('test-connection')"
      >
        <TestTubeIcon v-if="!testing" class="w-4 h-4 mr-2" />
        Test Connection
      </Button>
    </template>

    <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
      <div class="md:col-span-2">
        <Input
          :model-value="modelValue.url"
          label="Seerr URL"
          type="url"
          placeholder="https://overseerr.example.com"
          :icon="GlobeIcon"
          required
          :error="errors?.overseerr_url"
          helper-text="Full URL to your Seerr instance"
          @update:model-value="updateField('url', $event)"
        />
      </div>

      <div class="md:col-span-2">
        <Input
          :model-value="modelValue.apiKey"
          label="API Key"
          type="password"
          placeholder="Enter your Seerr API key"
          :icon="KeyIcon"
          required
          :error="errors?.overseerr_api_key"
          helper-text="Found in Seerr Settings → General → API Key. Leave a masked value unchanged to keep the current key."
          @update:model-value="updateField('apiKey', $event)"
        />
      </div>

      <div>
        <p class="mb-2 text-sm font-medium text-foreground">4K Requests</p>
        <ToggleSwitch
          :model-value="modelValue.enable4k"
          aria-label="Send requests as 4K to Seerr"
          :label="modelValue.enable4k ? 'Enabled' : 'Disabled'"
          @update:model-value="updateField('enable4k', $event)"
        />
        <p class="mt-1.5 text-xs sm:text-sm text-muted-foreground">
          Send requests as 4K to Seerr
        </p>
      </div>
    </div>

    <div
      v-if="result"
      class="flex items-start gap-2.5 rounded-lg border p-3 text-sm"
      :class="result.connected
        ? 'border-success/30 bg-success/10'
        : 'border-danger/30 bg-danger/10'"
      role="status"
    >
      <component
        :is="result.connected ? CheckCircleIcon : XCircleIcon"
        class="mt-0.5 h-4 w-4 flex-shrink-0"
        :class="result.connected ? 'text-success' : 'text-danger'"
      />
      <div>
        <p class="font-medium" :class="result.connected ? 'text-success' : 'text-danger'">
          {{ result.connected ? 'Connected' : 'Connection failed' }}
        </p>
        <p v-if="result.message" class="mt-0.5 text-muted-foreground">
          {{ result.message }}
        </p>
      </div>
    </div>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Server as ServerIcon,
  TestTube as TestTubeIcon,
  Globe as GlobeIcon,
  Key as KeyIcon,
  CheckCircle as CheckCircleIcon,
  XCircle as XCircleIcon,
} from 'lucide-vue-next'

interface OverseerrConfig {
  url: string
  apiKey: string
  userId: string
  enable4k: boolean
}

interface TestResult {
  connected: boolean
  message?: string
}

interface Props {
  modelValue: OverseerrConfig
  testing?: boolean
  result?: TestResult | null
  errors?: Record<string, string>
}

const props = withDefaults(defineProps<Props>(), {
  testing: false,
  result: null,
})

const emit = defineEmits<{
  'update:modelValue': [value: OverseerrConfig]
  'test-connection': []
}>()

const updateField = (key: keyof OverseerrConfig, value: string | number | boolean) => {
  emit('update:modelValue', { ...props.modelValue, [key]: value } as OverseerrConfig)
}
</script>
