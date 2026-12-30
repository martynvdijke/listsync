<template>
  <SettingsSection
    title="Browser Push Notifications"
    description="Firebase Cloud Messaging for this browser"
    :icon="BellRingIcon"
  >
    <template #actions>
      <span
        class="inline-flex items-center rounded-full border px-2.5 py-1 text-xs font-medium"
        :class="registered
          ? 'border-success/30 bg-success/10 text-success'
          : 'border-border bg-muted/50 text-muted-foreground'"
      >
        {{ registered ? 'Registered' : 'Not registered' }}
      </span>
    </template>

    <dl class="grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-2">
      <div class="flex items-center justify-between gap-3">
        <dt class="text-muted-foreground">Browser support</dt>
        <dd :class="supported ? 'text-success' : 'text-warning'">
          {{ supported ? 'Supported' : 'Unavailable' }}
        </dd>
      </div>
      <div class="flex items-center justify-between gap-3">
        <dt class="text-muted-foreground">Permission</dt>
        <dd :class="permission === 'granted' ? 'text-success' : 'text-warning'">
          {{ permission }}
        </dd>
      </div>
      <div class="flex items-center justify-between gap-3">
        <dt class="text-muted-foreground">Server sender</dt>
        <dd :class="status.configured ? 'text-success' : 'text-warning'">
          {{ status.configured ? `Ready (${status.project_id})` : 'Not configured' }}
        </dd>
      </div>
      <div class="flex items-center justify-between gap-3">
        <dt class="text-muted-foreground">Registered devices</dt>
        <dd class="text-foreground">{{ status.token_count }}</dd>
      </div>
    </dl>

    <p v-if="status.error || error" class="text-sm text-warning break-words">
      {{ error || status.error }}
    </p>

    <div class="flex flex-wrap items-center gap-2">
      <Button
        v-if="!registered"
        variant="primary"
        size="sm"
        :loading="busy"
        :disabled="!supported || !clientConfigured"
        @click="onEnable"
      >
        <BellRingIcon v-if="!busy" class="w-4 h-4 mr-2" />
        Enable on this device
      </Button>
      <Button v-else variant="secondary" size="sm" :loading="busy" @click="onDisable">
        <BellOffIcon v-if="!busy" class="w-4 h-4 mr-2" />
        Disable on this device
      </Button>
      <Button
        variant="secondary"
        size="sm"
        :loading="busy"
        :disabled="!registered || !status.configured"
        @click="onTest"
      >
        <SendIcon v-if="!busy" class="w-4 h-4 mr-2" />
        Send test
      </Button>
    </div>

    <p class="text-xs sm:text-sm text-muted-foreground">
      Push notifications are delivered by Firebase even when the browser is closed. Each browser or
      device registers separately; the setting follows the signed-in account.
    </p>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  BellRing as BellRingIcon,
  BellOff as BellOffIcon,
  Send as SendIcon,
} from 'lucide-vue-next'
import { usePushNotifications } from '~/composables/usePushNotifications'

const {
  status,
  supported,
  clientConfigured,
  registered,
  busy,
  error,
  permission,
  init,
  enable,
  disable,
  sendTest,
} = usePushNotifications()

const toast = useToast()

const onEnable = async () => {
  if (await enable()) {
    toast.showSuccess('Push notifications enabled', 'This browser will receive ListSync notifications.')
  }
}

const onDisable = async () => {
  if (await disable()) {
    toast.showInfo('Push notifications disabled', 'This browser will no longer receive notifications.')
  }
}

const onTest = async () => {
  const result = await sendTest()
  if (result) {
    toast.showSuccess('Test sent', `Firebase accepted the notification for ${result.sent} device(s).`)
  }
}

onMounted(() => {
  init()
})
</script>
