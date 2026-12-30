<template>
  <SettingsSection
    title="Service Endpoints"
    description="Public URLs ListSync uses for links and API requests"
    :icon="NetworkIcon"
  >
    <div class="grid grid-cols-1 gap-4">
      <Input
        :model-value="modelValue.frontendDomain"
        label="Frontend Domain"
        type="url"
        placeholder="http://localhost:3222"
        :icon="GlobeIcon"
        :error="errors?.frontend_domain"
        helper-text="URL where this dashboard is reachable"
        @update:model-value="updateField('frontendDomain', $event)"
      />

      <Input
        :model-value="modelValue.backendDomain"
        label="Backend Domain"
        type="url"
        placeholder="http://localhost:4222"
        :icon="ServerIcon"
        :error="errors?.backend_domain"
        helper-text="URL where the ListSync API server is running"
        @update:model-value="updateField('backendDomain', $event)"
      />

      <Input
        :model-value="modelValue.nuxtPublicApiUrl"
        label="Nuxt Public API URL"
        type="url"
        placeholder="http://localhost:4222"
        :icon="LinkIcon"
        :error="errors?.nuxt_public_api_url"
        helper-text="Public API URL for browser requests (no /api suffix needed)"
        @update:model-value="updateField('nuxtPublicApiUrl', $event)"
      />
    </div>

    <p class="rounded-lg border border-border bg-muted/30 p-3 text-sm text-muted-foreground">
      Changing these URLs may require restarting the container before other services use the new values.
    </p>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Network as NetworkIcon,
  Globe as GlobeIcon,
  Server as ServerIcon,
  Link as LinkIcon,
} from 'lucide-vue-next'

interface ServiceEndpointsSettings {
  frontendDomain: string
  backendDomain: string
  nuxtPublicApiUrl: string
}

interface Props {
  modelValue: ServiceEndpointsSettings
  errors?: Record<string, string>
}

const props = defineProps<Props>()

const emit = defineEmits<{
  'update:modelValue': [value: ServiceEndpointsSettings]
}>()

const updateField = (key: keyof ServiceEndpointsSettings, value: string | number) => {
  emit('update:modelValue', { ...props.modelValue, [key]: value } as ServiceEndpointsSettings)
}
</script>
