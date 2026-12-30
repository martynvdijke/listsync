<template>
  <div
    class="space-y-6"
    :class="hasUnsavedChanges && !isLoading && !loadError ? 'pb-20 sm:pb-0' : ''"
  >
    <PageHeader
      title="Settings"
      description="Manage connections, sync schedule, notifications, and system options."
    >
      <template #badge>
        <span
          v-if="hasUnsavedChanges"
          class="inline-flex items-center gap-2 rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1 text-xs font-medium text-warning"
        >
          <span class="h-1.5 w-1.5 rounded-full bg-warning" />
          Unsaved changes
        </span>
      </template>

      <template #actions>
        <div class="hidden items-center gap-2 sm:flex">
          <Button
            variant="ghost"
            :disabled="isLoading || isSaving || isReloading || !hasUnsavedChanges"
            @click="handleDiscard"
          >
            Discard
          </Button>
          <Button
            variant="primary"
            :icon="SaveIcon"
            :loading="isSaving"
            :disabled="isLoading || isReloading || !hasUnsavedChanges"
            @click="handleSave"
          >
            Save changes
          </Button>
        </div>
      </template>
    </PageHeader>

    <Card class="glass-card border border-purple-500/30 overflow-hidden" no-padding>
      <!-- Tab Navigation -->
      <div class="border-b border-purple-500/20 bg-purple-500/5">
        <div
          role="tablist"
          aria-label="Settings sections"
          class="flex items-center gap-1 overflow-x-auto px-3 py-2 sm:px-4"
        >
          <button
            v-for="tab in tabs"
            :id="`tab-${tab.id}`"
            :key="tab.id"
            type="button"
            role="tab"
            :aria-selected="activeTab === tab.id"
            :aria-controls="`panel-${tab.id}`"
            :tabindex="activeTab === tab.id ? 0 : -1"
            class="flex flex-shrink-0 items-center gap-2 whitespace-nowrap rounded-lg border px-3 py-2 text-sm font-medium transition-colors"
            :class="activeTab === tab.id
              ? 'border-purple-500/30 bg-purple-600/20 text-purple-200'
              : 'border-transparent text-muted-foreground hover:bg-purple-500/10 hover:text-purple-200'"
            @click="activeTab = tab.id"
            @keydown="handleTabKeydown($event, tab.id)"
          >
            <component :is="tab.icon" class="h-4 w-4 flex-shrink-0" />
            {{ tab.label }}
          </button>
        </div>
      </div>

      <div class="p-4 sm:p-6">
        <!-- Loading -->
        <div v-if="isLoading" class="flex flex-col items-center justify-center gap-3 py-16 text-center">
          <div class="h-8 w-8 animate-spin rounded-full border-2 border-purple-500 border-t-transparent" />
          <p class="text-sm text-muted-foreground">Loading settings...</p>
        </div>

        <!-- Load error -->
        <div v-else-if="loadError" class="flex flex-col items-center justify-center gap-3 py-12 text-center">
          <AlertCircleIcon class="h-10 w-10 text-danger" />
          <h2 class="text-lg font-semibold text-foreground">Could not load settings</h2>
          <p class="max-w-md text-sm text-muted-foreground">{{ loadError }}</p>
          <Button variant="primary" :icon="RefreshIcon" @click="loadSettings()">
            Try again
          </Button>
        </div>

        <template v-else>
          <!-- General -->
          <div
            v-if="activeTab === 'general'"
            id="panel-general"
            role="tabpanel"
            aria-labelledby="tab-general"
            tabindex="0"
            class="space-y-4"
          >
            <OverseerrConfig
              v-model="settings.overseerr"
              :testing="testingOverseerr"
              :result="overseerrResult"
              :errors="allErrors"
              @test-connection="testOverseerrConnection"
            />
            <SyncSettings
              v-model="settings.sync"
              :errors="allErrors"
            />
          </div>

          <!-- APIs & Sources -->
          <div
            v-else-if="activeTab === 'sources'"
            id="panel-sources"
            role="tabpanel"
            aria-labelledby="tab-sources"
            tabindex="0"
            class="space-y-4"
          >
            <TraktApiSettings
              v-model="settings.traktApi"
              :errors="allErrors"
            />
            <TmdbApiSettings
              v-model="settings.tmdbApi"
              :errors="allErrors"
            />
            <ImdbBrowserSettings
              v-model="settings.imdbBrowser"
              :error="allErrors.imdb_browser_ws"
            />
          </div>

          <!-- Notifications -->
          <div
            v-else-if="activeTab === 'notifications'"
            id="panel-notifications"
            role="tabpanel"
            aria-labelledby="tab-notifications"
            tabindex="0"
            class="space-y-4"
          >
            <NotificationSettings
              v-model="settings.notifications"
              :testing="testingGotify"
              :errors="allErrors"
              @test-gotify="testGotifyNotification"
            />
            <PushNotificationSettings />
          </div>

          <!-- Users -->
          <div
            v-else-if="activeTab === 'users'"
            id="panel-users"
            role="tabpanel"
            aria-labelledby="tab-users"
            tabindex="0"
          >
            <UsersManagement
              :seerr-url="settings.overseerr.url || null"
              :default-user-id="settings.overseerr.userId || null"
              @update:default-user="handleDefaultUserUpdated"
            />
          </div>

          <!-- System -->
          <div
            v-else-if="activeTab === 'system'"
            id="panel-system"
            role="tabpanel"
            aria-labelledby="tab-system"
            tabindex="0"
            class="space-y-4"
          >
            <ServiceEndpointsSettings
              v-model="settings.serviceEndpoints"
              :errors="allErrors"
            />
            <AboutSection />
          </div>
        </template>
      </div>
    </Card>

    <!-- Mobile save bar -->
    <div
      v-if="hasUnsavedChanges && !isLoading && !loadError"
      class="fixed inset-x-0 bottom-0 z-40 border-t border-purple-500/30 bg-background/95 p-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] backdrop-blur sm:hidden"
    >
      <div class="flex items-center gap-2">
        <p class="flex-1 text-xs font-medium text-warning">Unsaved changes</p>
        <Button
          variant="ghost"
          size="sm"
          :disabled="isSaving || isReloading"
          @click="handleDiscard"
        >
          Discard
        </Button>
        <Button
          variant="primary"
          size="sm"
          :loading="isSaving"
          :disabled="isReloading"
          @click="handleSave"
        >
          Save
        </Button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  Save as SaveIcon,
  RefreshCw as RefreshIcon,
  AlertCircle as AlertCircleIcon,
  SlidersHorizontal as GeneralIcon,
  Key as SourcesIcon,
  Bell as NotificationsIcon,
  Users as UsersIcon,
  Server as SystemIcon,
} from 'lucide-vue-next'

interface SettingsState {
  overseerr: {
    url: string
    apiKey: string
    userId: string
    enable4k: boolean
  }
  traktApi: {
    clientId: string
    specialItemsLimit: number
  }
  tmdbApi: {
    apiKey: string
  }
  sync: {
    interval: number
    automatedMode: boolean
    timezone: string
  }
  notifications: {
    gotifyUrl: string
    gotifyToken: string
    gotifyEnabled: boolean
  }
  serviceEndpoints: {
    frontendDomain: string
    backendDomain: string
    nuxtPublicApiUrl: string
  }
  imdbBrowser: {
    wsUrl: string
  }
}

const createDefaultSettings = (): SettingsState => ({
  overseerr: {
    url: '',
    apiKey: '',
    userId: '1',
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
  imdbBrowser: {
    wsUrl: '',
  },
})

useHead({
  title: 'Settings',
})

const { showSuccess, showError, showInfo } = useToast()
const api = useApiService()
const route = useRoute()
const router = useRouter()

// Tabs
const tabs = [
  { id: 'general', label: 'General', icon: GeneralIcon },
  { id: 'sources', label: 'APIs & Sources', icon: SourcesIcon },
  { id: 'notifications', label: 'Notifications', icon: NotificationsIcon },
  { id: 'users', label: 'Users', icon: UsersIcon },
  { id: 'system', label: 'System', icon: SystemIcon },
]

const tabIds = tabs.map(tab => tab.id)

// Old ?tab= values from before the tab cleanup still resolve.
const legacyTabMap: Record<string, string> = {
  core: 'general',
  'api-keys': 'sources',
  integrations: 'notifications',
  advanced: 'system',
  about: 'system',
}

const resolveTabFromQuery = (value: unknown) => {
  const candidate = Array.isArray(value) ? value[0] : value
  if (typeof candidate !== 'string') return 'general'
  const mapped = legacyTabMap[candidate] || candidate
  return tabIds.includes(mapped) ? mapped : 'general'
}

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
const settings = ref<SettingsState>(createDefaultSettings())
const savedSnapshot = ref('')
const isLoading = ref(true)
const isSaving = ref(false)
const isReloading = ref(false)
const loadError = ref('')
const serverErrors = ref<Record<string, string>>({})
const overseerrResult = ref<{ connected: boolean; message?: string } | null>(null)

const serialize = (value: SettingsState) => JSON.stringify(value)

const hasUnsavedChanges = computed(() => (
  savedSnapshot.value !== '' && serialize(settings.value) !== savedSnapshot.value
))

// Validation for fields the backend also checks, so mistakes show next to the field.
const validationErrors = computed<Record<string, string>>(() => {
  const errors: Record<string, string> = {}

  const interval = Number(settings.value.sync.interval)
  if (
    settings.value.sync.interval === null ||
    (settings.value.sync.interval as unknown) === '' ||
    !Number.isFinite(interval) ||
    interval < 1 ||
    interval > 168
  ) {
    errors.sync_interval = 'Enter a number between 1 and 168.'
  }

  const ws = settings.value.imdbBrowser.wsUrl.trim()
  if (ws) {
    let valid = false
    try {
      const parsed = new URL(ws)
      valid = (parsed.protocol === 'ws:' || parsed.protocol === 'wss:') && Boolean(parsed.hostname)
    } catch {
      valid = false
    }
    if (!valid) {
      errors.imdb_browser_ws = 'Enter a valid ws:// or wss:// URL.'
    }
  }

  return errors
})

const allErrors = computed<Record<string, string>>(() => ({
  ...serverErrors.value,
  ...validationErrors.value,
}))

const fieldTabs: Record<string, string> = {
  overseerr_url: 'general',
  overseerr_api_key: 'general',
  overseerr_user_id: 'general',
  overseerr_4k: 'general',
  sync_interval: 'general',
  auto_sync: 'general',
  timezone: 'general',
  trakt_client_id: 'sources',
  trakt_special_items_limit: 'sources',
  tmdb_key: 'sources',
  imdb_browser_ws: 'sources',
  gotify_url: 'notifications',
  gotify_token: 'notifications',
  gotify_enabled: 'notifications',
  frontend_domain: 'system',
  backend_domain: 'system',
  nuxt_public_api_url: 'system',
}

const focusFirstError = (errors: Record<string, string>) => {
  const firstKey = Object.keys(errors)[0]
  if (!firstKey) return
  activeTab.value = fieldTabs[firstKey] || activeTab.value
  nextTick(() => {
    document.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
  })
}

// Clear server-side errors as soon as the user edits a field.
watch(settings, () => {
  if (Object.keys(serverErrors.value).length > 0) {
    serverErrors.value = {}
  }
  if (overseerrResult.value) {
    overseerrResult.value = null
  }
}, { deep: true })

const loadSettings = async (options: { silent?: boolean } = {}) => {
  if (options.silent) {
    isReloading.value = true
  } else {
    isLoading.value = true
  }
  loadError.value = ''

  try {
    const [configResult, syncIntervalResult] = await Promise.all([
      api.getConfig(),
      api.getSyncInterval().catch(() => null),
    ])
    const config = configResult as Record<string, any> | null
    const syncIntervalData = syncIntervalResult as any

    if (!config) {
      throw new Error('The server returned no settings.')
    }

    settings.value = {
      overseerr: {
        url: config.overseerr_url || '',
        apiKey: config.overseerr_api_key || '',
        userId: String(config.overseerr_user_id ?? '1'),
        enable4k: Boolean(config.overseerr_4k),
      },
      traktApi: {
        clientId: config.trakt_client_id || '',
        specialItemsLimit: Number(config.trakt_special_items_limit) || 20,
      },
      tmdbApi: {
        apiKey: config.tmdb_key || '',
      },
      sync: {
        interval: Number(syncIntervalData?.interval_hours ?? config.sync_interval ?? 24) || 24,
        automatedMode: config.auto_sync ?? true,
        timezone: config.timezone || 'UTC',
      },
      notifications: {
        gotifyUrl: config.gotify_url || '',
        gotifyToken: config.gotify_token || '',
        gotifyEnabled: Boolean(config.gotify_enabled),
      },
      serviceEndpoints: {
        frontendDomain: config.frontend_domain || 'http://localhost:3222',
        backendDomain: config.backend_domain || 'http://localhost:4222',
        nuxtPublicApiUrl: config.nuxt_public_api_url || 'http://localhost:4222',
      },
      imdbBrowser: {
        wsUrl: config.imdb_browser_ws || '',
      },
    }

    serverErrors.value = {}
    await nextTick()
    savedSnapshot.value = serialize(settings.value)
  } catch (error: any) {
    loadError.value = error?.message || 'Unable to load settings from the server.'
    if (options.silent) {
      showError('Could not reload settings', loadError.value)
    }
  } finally {
    isLoading.value = false
    isReloading.value = false
  }
}

const buildPayload = () => ({
  // Seerr
  overseerr_url: settings.value.overseerr.url.trim(),
  overseerr_api_key: settings.value.overseerr.apiKey.trim(),
  overseerr_user_id: settings.value.overseerr.userId,
  overseerr_4k: settings.value.overseerr.enable4k,

  // Trakt & TMDB
  trakt_client_id: settings.value.traktApi.clientId.trim(),
  trakt_special_items_limit: Number(settings.value.traktApi.specialItemsLimit) || 20,
  tmdb_key: settings.value.tmdbApi.apiKey.trim(),

  // Sync
  sync_interval: Number(settings.value.sync.interval),
  auto_sync: settings.value.sync.automatedMode,
  timezone: settings.value.sync.timezone,

  // Notifications
  gotify_url: settings.value.notifications.gotifyUrl.trim(),
  gotify_token: settings.value.notifications.gotifyToken.trim(),
  gotify_enabled: settings.value.notifications.gotifyEnabled,

  // Service endpoints
  frontend_domain: settings.value.serviceEndpoints.frontendDomain.trim(),
  backend_domain: settings.value.serviceEndpoints.backendDomain.trim(),
  nuxt_public_api_url: settings.value.serviceEndpoints.nuxtPublicApiUrl.trim(),

  // IMDb browser fallback
  imdb_browser_ws: settings.value.imdbBrowser.wsUrl.trim(),
})

const extractFieldErrors = (error: any): Record<string, string> => {
  const detailErrors = error?.originalError?.data?.detail?.errors || error?.data?.detail?.errors
  if (detailErrors && typeof detailErrors === 'object') {
    return Object.fromEntries(
      Object.entries(detailErrors).map(([key, value]) => [key, String(value)])
    )
  }

  // Fallback: the API helper flattens validation errors into "field: reason" lines.
  const parsed: Record<string, string> = {}
  const message: string = error?.message || ''
  for (const line of message.split('\n')) {
    const match = line.match(/^([a-z0-9_]+):\s+(.+)$/i)
    if (match) parsed[match[1]] = match[2]
  }
  return parsed
}

const handleSave = async () => {
  if (isSaving.value || isReloading.value || isLoading.value) return

  if (Object.keys(validationErrors.value).length > 0) {
    focusFirstError(validationErrors.value)
    showError('Settings not saved', 'Check the highlighted field before saving.')
    return
  }

  isSaving.value = true
  serverErrors.value = {}

  const before = savedSnapshot.value
    ? JSON.parse(savedSnapshot.value) as SettingsState
    : null
  const endpointsChanged = before
    ? JSON.stringify(before.serviceEndpoints) !== JSON.stringify(settings.value.serviceEndpoints)
    : false

  try {
    await api.updateConfig(buildPayload())
    await nextTick()
    savedSnapshot.value = serialize(settings.value)
    showSuccess(
      'Settings saved',
      endpointsChanged
        ? 'Service endpoint changes may need a container restart.'
        : 'Your changes are active immediately.'
    )
  } catch (error: any) {
    const fieldErrors = extractFieldErrors(error)
    if (Object.keys(fieldErrors).length > 0) {
      serverErrors.value = fieldErrors
      focusFirstError(fieldErrors)
      showError('Settings not saved', 'Some fields need attention.')
    } else {
      showError('Save failed', error?.message || 'Unable to save settings.')
    }
  } finally {
    isSaving.value = false
  }
}

const handleDiscard = async () => {
  if (!hasUnsavedChanges.value || isReloading.value || isSaving.value) return
  if (typeof window !== 'undefined' && !window.confirm('Discard your unsaved changes?')) return

  await loadSettings({ silent: true })
  if (!loadError.value) {
    showInfo('Changes discarded', 'Reloaded the saved settings.')
  }
}

// Connection test (uses the saved settings on the server)
const testingOverseerr = ref(false)

const testOverseerrConnection = async () => {
  if (testingOverseerr.value) return
  testingOverseerr.value = true
  overseerrResult.value = null

  try {
    const status: any = await api.checkOverseerr()
    if (status?.isConnected) {
      overseerrResult.value = { connected: true }
      showSuccess('Connection successful', 'Seerr is connected and working.')
    } else {
      const message = status?.error || 'Unable to connect to Seerr'
      overseerrResult.value = { connected: false, message }
      showError('Connection failed', message)
    }
  } catch (error: any) {
    const message = error?.message || 'Unable to connect to Seerr'
    overseerrResult.value = { connected: false, message }
    showError('Connection failed', message)
  } finally {
    testingOverseerr.value = false
  }
}

// Gotify test
const testingGotify = ref(false)
const isMaskedSecret = (value: string) => value.startsWith('****') || /^\*+$/.test(value)

const testGotifyNotification = async () => {
  if (testingGotify.value) return

  const url = settings.value.notifications.gotifyUrl.trim()
  const token = settings.value.notifications.gotifyToken.trim()

  if (!url || !token) {
    showError('Gotify settings required', 'Enter both the Gotify server URL and app token before testing.')
    return
  }

  testingGotify.value = true
  try {
    showInfo('Sending test', 'Sending a test notification to Gotify...')
    // A masked token means "keep the stored secret"; omit it so the server uses the saved token.
    await api.testGotifyNotification(url, isMaskedSecret(token) ? undefined : token)
    showSuccess('Test sent', 'Check your Gotify app for the test notification.')
  } catch (error: any) {
    showError('Test failed', error?.message || 'Unable to send test notification.')
  } finally {
    testingGotify.value = false
  }
}

// The default Seerr user is saved immediately from the Users tab.
const handleDefaultUserUpdated = (userId: string) => {
  settings.value.overseerr.userId = userId
  if (savedSnapshot.value) {
    const baseline = JSON.parse(savedSnapshot.value) as SettingsState
    baseline.overseerr.userId = userId
    savedSnapshot.value = serialize(baseline)
  }
}

onMounted(() => {
  if (route.query.tab && route.query.tab !== activeTab.value) {
    router.replace({ query: { ...route.query, tab: activeTab.value } })
  }
  loadSettings()
})
</script>
