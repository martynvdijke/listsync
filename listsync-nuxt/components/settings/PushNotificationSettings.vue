<template>
  <Card class="glass-card border border-purple-500/30 hover:border-purple-400/50 transition-all duration-300">
    <div class="space-y-6">
      <div class="flex items-center gap-2.5">
        <div class="p-2 rounded-lg bg-gradient-to-br from-purple-600/20 to-purple-500/10 border border-purple-500/30">
          <BellRingIcon class="w-4 h-4 text-purple-400" />
        </div>
        <div>
          <h3 class="text-base font-bold titillium-web-semibold">Browser Push Notifications</h3>
          <p class="text-[10px] text-muted-foreground font-medium">
            Firebase Cloud Messaging for this browser
          </p>
        </div>
      </div>

      <div class="p-4 rounded-lg bg-gradient-to-br from-purple-600/20 to-purple-500/10 border border-purple-500/25 space-y-4">
        <div class="flex items-center justify-between gap-3">
          <div class="flex items-center gap-2">
            <SmartphoneIcon class="w-4 h-4 text-purple-400" />
            <span class="text-xs font-bold text-purple-300 uppercase tracking-wide">This device</span>
          </div>
          <span
            :class="[
              'text-xs font-bold px-2 py-1 rounded-full border',
              registered
                ? 'text-green-400 border-green-500/40 bg-green-500/10'
                : 'text-gray-400 border-gray-500/40 bg-gray-500/10'
            ]"
          >
            {{ registered ? 'REGISTERED' : 'NOT REGISTERED' }}
          </span>
        </div>

        <div class="grid gap-2 text-xs text-muted-foreground">
          <div class="flex items-center justify-between gap-3">
            <span>Browser support</span>
            <span :class="supported ? 'text-green-400' : 'text-amber-400'">
              {{ supported ? 'Supported' : 'Unavailable' }}
            </span>
          </div>
          <div class="flex items-center justify-between gap-3">
            <span>Permission</span>
            <span :class="permission === 'granted' ? 'text-green-400' : 'text-amber-400'">
              {{ permission }}
            </span>
          </div>
          <div class="flex items-center justify-between gap-3">
            <span>Server sender</span>
            <span :class="status.configured ? 'text-green-400' : 'text-amber-400'">
              {{ status.configured ? `Ready (${status.project_id})` : 'Not configured' }}
            </span>
          </div>
          <div class="flex items-center justify-between gap-3">
            <span>Registered devices</span>
            <span class="text-foreground">{{ status.token_count }}</span>
          </div>
        </div>

        <p v-if="status.error || error" class="text-xs text-amber-400 break-words">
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
            <BellRingIcon class="w-4 h-4 mr-2" />
            Enable on this device
          </Button>
          <Button v-else variant="secondary" size="sm" :loading="busy" @click="onDisable">
            <BellOffIcon class="w-4 h-4 mr-2" />
            Disable on this device
          </Button>
          <Button
            variant="secondary"
            size="sm"
            :loading="busy"
            :disabled="!registered || !status.configured"
            @click="onTest"
          >
            <SendIcon class="w-4 h-4 mr-2" />
            Send test
          </Button>
        </div>

        <p class="text-xs text-muted-foreground">
          Push notifications are delivered by Firebase when the browser is closed too. Each browser or
          device registers separately; the setting follows the signed-in account.
        </p>
      </div>
    </div>
  </Card>
</template>

<script setup lang="ts">
import {
  BellRing as BellRingIcon,
  BellOff as BellOffIcon,
  Send as SendIcon,
  Smartphone as SmartphoneIcon,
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
