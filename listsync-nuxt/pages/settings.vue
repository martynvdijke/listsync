<template>
  <div class="space-y-8 pb-24 lg:pb-8">
    <!-- Page Header -->
    <div class="flex flex-col md:flex-row md:items-center justify-between gap-4">
      <div>
        <h1 class="text-4xl font-bold text-foreground titillium-web-bold flex items-center gap-3">
          <span class="bg-gradient-to-r from-purple-400 to-purple-600 bg-clip-text text-transparent">
            Settings
          </span>
          <!-- Unsaved Changes Indicator -->
          <span
            v-if="hasUnsavedChanges"
            class="inline-flex items-center gap-2 px-3 py-1 text-sm font-semibold text-amber-400 bg-amber-500/10 border border-amber-500/30 rounded-lg animate-pulse-slow"
          >
            <span class="w-2 h-2 rounded-full bg-amber-400"></span>
            Unsaved Changes
          </span>
        </h1>
        <p class="text-muted-foreground mt-2 text-base">
          Configure your ListSync instance
        </p>
      </div>

      <div class="flex items-center gap-3">
        <Button
          variant="ghost"
          :icon="RefreshIcon"
          size="lg"
          :disabled="isSaving"
          @click="handleReset"
        >
          Reset
        </Button>
        <Button
          variant="primary"
          :icon="SaveIcon"
          size="lg"
          :loading="isSaving"
          :disabled="!hasUnsavedChanges"
          @click="handleSave"
        >
          Save Changes
        </Button>
      </div>
    </div>

    <!-- Settings Tabs -->
    <Card class="glass-card border border-purple-500/30 overflow-hidden">
      <!-- Tab Navigation -->
      <div class="border-b border-purple-500/20 bg-purple-500/5">
        <div role="tablist" aria-label="Settings sections" class="flex items-center gap-2 overflow-x-auto px-4 py-2">
          <button
            v-for="tab in tabs"
            :id="`tab-${tab.id}`"
            :key="tab.id"
            type="button"
            role="tab"
            :aria-selected="activeTab === tab.id"
            :aria-controls="`panel-${tab.id}`"
            :tabindex="activeTab === tab.id ? 0 : -1"
            class="flex items-center gap-2 px-4 py-2.5 rounded-lg whitespace-nowrap transition-all duration-200 relative"
            :class="[
              activeTab === tab.id
                ? 'bg-purple-600/20 text-purple-300 border border-purple-500/30 shadow-sm'
                : 'hover:bg-purple-500/10 text-muted-foreground hover:text-purple-300 border border-transparent'
            ]"
            @click="activeTab = tab.id"
            @keydown="handleTabKeydown($event, tab.id)"
          >
            <component :is="tab.icon" class="w-4 h-4 flex-shrink-0" />
            <span class="text-sm font-bold uppercase tracking-wide">{{ tab.label }}</span>
          </button>
        </div>
      </div>

      <!-- Tab Content -->
      <div class="p-6">
        <!-- Core Settings Tab -->
        <div v-if="activeTab === 'core'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0" class="space-y-6">
          <!-- Seerr Configuration -->
          <OverseerrConfig
            v-model="settings.overseerr"
            @test-connection="testOverseerrConnection"
          />

          <!-- Sync Settings -->
          <SyncSettings
            v-model="settings.sync"
          />
        </div>

        <!-- API Keys Tab -->
        <div v-if="activeTab === 'api-keys'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0" class="space-y-6">
          <!-- Trakt API Settings -->
          <TraktApiSettings
            v-model="settings.traktApi"
          />

          <!-- TMDB API Settings -->
          <TmdbApiSettings
            v-model="settings.tmdbApi"
          />
        </div>

        <!-- Integrations Tab -->
        <div v-if="activeTab === 'integrations'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0" class="space-y-6">
          <!-- Notification Settings -->
          <NotificationSettings
            v-model="settings.notifications"
            @test-gotify="testGotifyNotification"
          />

          <!-- Browser push (Firebase Cloud Messaging) -->
          <PushNotificationSettings />
        </div>

        <!-- Advanced Tab -->
        <div v-if="activeTab === 'advanced'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0" class="space-y-6">
          <!-- Service Endpoints -->
          <ServiceEndpointsSettings
            v-model="settings.serviceEndpoints"
          />
        </div>

        <!-- Users Tab -->
        <div v-if="activeTab === 'users'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0">
          <UsersManagement />
        </div>

        <!-- About Tab -->
        <div v-if="activeTab === 'about'" role="tabpanel" :id="`panel-${activeTab}`" :aria-labelledby="`tab-${activeTab}`" tabindex="0">
          <AboutSection />
        </div>
      </div>
    </Card>

    <!-- Save Footer (Sticky on mobile) -->
    <div
      v-if="hasUnsavedChanges"
      class="fixed bottom-0 left-0 right-0 lg:hidden bg-gradient-to-r from-amber-500/20 to-orange-500/20 backdrop-blur-lg border-t-2 border-amber-500/50 p-4 z-40 shadow-2xl shadow-amber-500/20"
    >
      <div class="flex items-center gap-3">
        <Button
          variant="ghost"
          class="flex-1"
          :disabled="isSaving"
          @click="handleReset"
        >
          Reset
        </Button>
        <Button
          variant="primary"
          class="flex-1"
          :loading="isSaving"
          @click="handleSave"
        >
          Save Changes
        </Button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  RefreshCw as RefreshIcon,
  Save as SaveIcon,
  Settings as SettingsIcon,
  Key as KeyIcon,
  Bell as BellIcon,
  Code as CodeIcon,
  Info as InfoIcon,
  Users as UsersIcon,
} from 'lucide-vue-next'

const { showSuccess, showError, showInfo } = useToast()

// Set page title
useHead({
  title: 'Settings - ListSync',
})

const route = useRoute()
const router = useRouter()

// Tab definitions
const tabs = [
  {
    id: 'core',
    label: 'Core',
    icon: SettingsIcon,
    description: 'Seerr and sync settings',
  },
  {
    id: 'api-keys',
    label: 'API Keys',
    icon: KeyIcon,
    description: 'Trakt and TMDB API keys',
  },
  {
    id: 'integrations',
    label: 'Integrations',
    icon: BellIcon,
    description: 'Gotify notifications',
  },
  {
    id: 'users',
    label: 'Users',
    icon: UsersIcon,
    description: 'Manage Seerr users for per-list assignment',
  },
  {
    id: 'advanced',
    label: 'Advanced',
    icon: CodeIcon,
    description: 'Service endpoints and advanced options',
  },
  {
    id: 'about',
    label: 'About',
    icon: InfoIcon,
    description: 'System information',
  },
]

const tabIds = tabs.map(tab => tab.id)
const resolveTabFromQuery = (value: unknown) => {
  const candidate = Array.isArray(value) ? value[0] : value
  return typeof candidate === 'string' && tabIds.includes(candidate) ? candidate : 'core'
}

// Tab state synced with ?tab= so the active section survives reloads and deep links
const activeTab = ref(resolveTabFromQuery(route.query.tab))

watch(activeTab, (tab) => {
  if (route.query.tab === tab) return
  router.replace({ query: { ...route.query, tab } })
})

watch(() => route.query.tab, (tab) => {
  const resolved = resolveTabFromQuery(tab)
  if (resolved !== activeTab.value) {
    activeTab.value = resolved
  }
})

const handleTabKeydown = (event: KeyboardEvent, currentId: string) => {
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
  activeTab.value = nextId
  nextTick(() => {
    document.getElementById(`tab-${nextId}`)?.focus()
  })
}

// State
const isSaving = ref(false)
const hasUnsavedChanges = ref(false)
const settings = ref({
  overseerr: {
    url: '',
    apiKey: '',
    userId: '',
    enable4k: false,
  },
  traktApi: {
    clientId: '',
    specialItemsLimit: 20,
  },
  tmdbApi: {
    apiKey: '',
  },
  sync: {
    interval: 24,
    automatedMode: true,
    timezone: 'UTC',
  },
  notifications: {
    gotifyUrl: '',
    gotifyToken: '',
    gotifyEnabled: false,
  },
  serviceEndpoints: {
    frontendDomain: '',
    backendDomain: '',
    nuxtPublicApiUrl: '',
  },
})

// Watch for changes to settings
watch(settings, () => {
  hasUnsavedChanges.value = true
}, { deep: true })

// Load settings on mount
const loadSettings = async () => {
  try {
    const api = useApiService()

    // Fetch both config and sync interval
    const [config, syncIntervalData] = await Promise.all([
      api.getConfig(),
      api.getSyncInterval()
    ])

    // Map API response to settings
    if (config) {
      settings.value.overseerr = {
        url: config.overseerr_url || '',
        apiKey: config.overseerr_api_key || '',
        userId: config.overseerr_user_id || '',
        enable4k: config.overseerr_4k || false,
      }

      settings.value.traktApi = {
        clientId: config.trakt_client_id || '',
        specialItemsLimit: config.trakt_special_items_limit || 20,
      }

      settings.value.tmdbApi = {
        apiKey: config.tmdb_key || '',
      }

      // Use database sync interval if available, otherwise use environment
      settings.value.sync = {
        interval: syncIntervalData?.interval_hours || config.sync_interval || 24,
        automatedMode: config.auto_sync || true,
        timezone: config.timezone || 'UTC',
      }

      settings.value.notifications = {
        gotifyUrl: config.gotify_url || '',
        gotifyToken: config.gotify_token || '',
        gotifyEnabled: config.gotify_enabled || false,
      }

      settings.value.serviceEndpoints = {
        frontendDomain: config.frontend_domain || 'http://localhost:3222',
        backendDomain: config.backend_domain || 'http://localhost:4222',
        nuxtPublicApiUrl: config.nuxt_public_api_url || 'http://localhost:4222',
      }
    }

    // Reset unsaved changes flag after loading
    await nextTick()
    hasUnsavedChanges.value = false
  } catch (error) {
    console.error('Error loading settings:', error)
  }
}

// Save settings
const handleSave = async () => {
  isSaving.value = true
  try {
    const api = useApiService()

    // Update sync interval in database (this is the active config)
    await api.updateSyncInterval(settings.value.sync.interval)

    // Prepare payload for other settings
    const payload = {
      // Seerr Configuration
      overseerr_url: settings.value.overseerr.url,
      overseerr_api_key: settings.value.overseerr.apiKey,
      overseerr_user_id: settings.value.overseerr.userId,
      overseerr_4k: settings.value.overseerr.enable4k,

      // Trakt API
      trakt_client_id: settings.value.traktApi.clientId,
      trakt_special_items_limit: settings.value.traktApi.specialItemsLimit,

      // TMDB API
      tmdb_key: settings.value.tmdbApi.apiKey,

      // Sync Settings
      sync_interval: settings.value.sync.interval,
      auto_sync: settings.value.sync.automatedMode,
      timezone: settings.value.sync.timezone,

      // Notifications
      gotify_url: settings.value.notifications.gotifyUrl,
      gotify_token: settings.value.notifications.gotifyToken,
      gotify_enabled: settings.value.notifications.gotifyEnabled,

      // Service Endpoints
      frontend_domain: settings.value.serviceEndpoints.frontendDomain,
      backend_domain: settings.value.serviceEndpoints.backendDomain,
      nuxt_public_api_url: settings.value.serviceEndpoints.nuxtPublicApiUrl,
    }

    await api.updateConfig(payload)
    hasUnsavedChanges.value = false
    showSuccess('Settings Saved', 'Sync interval updated in database. Other settings require container restart.')
  } catch (error: any) {
    showError('Save Failed', error.message)
  } finally {
    isSaving.value = false
  }
}

// Reset settings
const handleReset = () => {
  loadSettings()
  showInfo('Settings Reset', 'Settings have been reloaded')
}

// Test Seerr connection
const testOverseerrConnection = async () => {
  try {
    const api = useApiService()
    const status = await api.checkOverseerr()

    if (status.isConnected) {
      showSuccess('Connection Successful', 'Seerr is connected and working')
    } else {
      showError('Connection Failed', status.error || 'Unable to connect to Seerr')
    }
  } catch (error: any) {
    showError('Connection Failed', error.message)
  }
}

// Test Gotify notification
const testGotifyNotification = async () => {
  try {
    if (!settings.value.notifications.gotifyUrl?.trim() || !settings.value.notifications.gotifyToken?.trim()) {
      showError('Gotify Config Required', 'Please enter both Gotify server URL and app token before testing')
      return
    }
    showInfo('Sending Test', 'Sending test notification to Gotify...')
    const api = useApiService()
    await api.testGotifyNotification(settings.value.notifications.gotifyUrl, settings.value.notifications.gotifyToken)
    showSuccess('Test Sent', 'Check your Gotify app for the test notification')
  } catch (error: any) {
    showError('Test Failed', error.message || 'Unable to send test notification')
  }
}

// Load settings on mount
onMounted(() => {
  loadSettings()
})
</script>
