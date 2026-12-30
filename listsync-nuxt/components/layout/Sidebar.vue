<template>
  <aside :class="sidebarClasses" aria-label="Sidebar">
    <!-- Logo / Header -->
    <div :class="['flex items-center border-b border-purple-500/20 py-5 transition-all duration-300', uiStore.sidebarCollapsed ? 'justify-center px-3' : 'justify-between px-5']">
      <NuxtLink to="/" class="flex items-center gap-3 text-foreground hover:text-purple-300 transition-colors">
        <div class="flex h-10 w-10 flex-shrink-0 items-center justify-center overflow-hidden rounded-lg bg-purple-500/20">
          <img
            :src="logoImage"
            alt="ListSync"
            class="h-9 w-9 object-contain"
          />
        </div>
        <span v-if="!uiStore.sidebarCollapsed" class="text-xl font-bold tracking-tight">
          ListSync
        </span>
      </NuxtLink>

      <!-- Collapse Toggle (Desktop) -->
      <button
        v-if="!isMobile && !uiStore.sidebarCollapsed"
        type="button"
        class="rounded-lg p-2 text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
        :aria-label="uiStore.sidebarCollapsed ? 'Expand sidebar' : 'Collapse sidebar'"
        @click="uiStore.toggleSidebar"
      >
        <component :is="uiStore.sidebarCollapsed ? ChevronRightIcon : ChevronLeftIcon" :size="18" />
      </button>

      <!-- Close Button (Mobile) -->
      <button
        v-if="isMobile"
        type="button"
        class="rounded-lg p-2 text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground lg:hidden"
        aria-label="Close menu"
        @click="uiStore.closeMobileMenu"
      >
        <component :is="XIcon" :size="20" />
      </button>
    </div>

    <!-- Expand Button (When Collapsed) -->
    <div v-if="!isMobile && uiStore.sidebarCollapsed" class="flex justify-center px-3 py-2">
      <button
        type="button"
        class="rounded-lg p-2 text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
        aria-label="Expand sidebar"
        @click="uiStore.toggleSidebar"
      >
        <component :is="ChevronRightIcon" :size="18" />
      </button>
    </div>

    <!-- Navigation -->
    <nav class="flex-1 overflow-y-auto custom-scrollbar px-3 py-4" aria-label="Main navigation">
      <template v-for="(group, index) in navigationGroups" :key="group.label">
        <div
          v-if="index > 0"
          :class="uiStore.sidebarCollapsed ? 'my-2 border-t border-purple-500/15' : 'pt-4'"
        >
          <p
            v-if="!uiStore.sidebarCollapsed"
            class="px-3 pb-1.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/70"
          >
            {{ group.label }}
          </p>
        </div>

        <div class="space-y-1">
          <NuxtLink
            v-for="item in group.items"
            :key="item.path"
            :to="item.path"
            :title="uiStore.sidebarCollapsed ? item.label : undefined"
            :aria-current="isActivePath(item.path) ? 'page' : undefined"
            :class="navItemClasses(item.path)"
            @click="handleNavClick"
          >
            <component :is="item.icon" :size="18" class="flex-shrink-0" />
            <span v-if="!uiStore.sidebarCollapsed" class="flex-1">{{ item.label }}</span>
          </NuxtLink>
        </div>
      </template>
    </nav>

    <!-- Signed-in user -->
    <div v-if="authSession.authenticated && authSession.oidc_enabled" class="border-t border-purple-500/20 px-3 py-3">
      <div v-if="!uiStore.sidebarCollapsed" :class="footerClasses">
        <div class="flex items-center gap-2.5">
          <div class="flex h-8 w-8 flex-shrink-0 items-center justify-center rounded-full bg-purple-500/20">
            <UserRoundIcon :size="16" class="text-purple-300" />
          </div>
          <div class="min-w-0 flex-1">
            <p class="truncate text-xs font-semibold text-foreground">
              {{ authSession.name || authSession.email }}
            </p>
            <p class="truncate text-[10px] text-muted-foreground">
              {{ authSession.source === 'forward-auth' ? 'Signed in via Authelia' : 'Signed in with OIDC' }}
            </p>
          </div>
          <button
            type="button"
            class="rounded-lg p-2 text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground disabled:opacity-50"
            :disabled="signingOut"
            title="Sign out"
            aria-label="Sign out"
            @click="handleSignOut"
          >
            <LogOutIcon :size="15" />
          </button>
        </div>
      </div>
      <button
        v-else
        type="button"
        class="mx-auto flex rounded-lg p-2 text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground disabled:opacity-50"
        :disabled="signingOut"
        title="Sign out"
        aria-label="Sign out"
        @click="handleSignOut"
      >
        <LogOutIcon :size="18" />
      </button>
    </div>

    <!-- Combined sync + system status -->
    <div v-if="systemStore.health || syncStore.liveSyncStatus" class="border-t border-purple-500/20 px-3 py-3">
      <div :class="footerClasses">
        <div class="flex items-center gap-2.5">
          <div :class="statusDotClass" />
          <div v-if="!uiStore.sidebarCollapsed" class="min-w-0 flex-1">
            <p class="truncate text-xs font-semibold text-foreground">{{ syncStatusText }}</p>
            <p class="truncate text-[10px] text-muted-foreground">
              {{ systemStore.isHealthy ? 'System healthy' : 'System issue' }}
            </p>
          </div>
        </div>
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
import {
  LayoutDashboard as DashboardIcon,
  List as ListIcon,
  FolderKanban as CollectionsIcon,
  Database as DatabaseIcon,
  RefreshCw as SyncIcon,
  History as HistoryIcon,
  Activity as ActivityIcon,
  Settings as SettingsIcon,
  FileText as LogsIcon,
  ChevronLeft as ChevronLeftIcon,
  ChevronRight as ChevronRightIcon,
  X as XIcon,
  UserRound as UserRoundIcon,
  LogOut as LogOutIcon,
} from 'lucide-vue-next'
import logoImage from '~/assets/images/list-sync-logo.webp'

const route = useRoute()
const uiStore = useUIStore()
const systemStore = useSystemStore()
const syncStore = useSyncStore()
const { session: authSession, loadAuth, signOut } = useAuth()

const isMobile = ref(false)
const signingOut = ref(false)

const navigationGroups = [
  {
    label: 'Overview',
    items: [
      { label: 'Dashboard', path: '/', icon: DashboardIcon },
    ],
  },
  {
    label: 'Library',
    items: [
      { label: 'Lists', path: '/lists', icon: ListIcon },
      { label: 'Collections', path: '/collections', icon: CollectionsIcon },
      { label: 'Items', path: '/items', icon: DatabaseIcon },
    ],
  },
  {
    label: 'Sync',
    items: [
      { label: 'Sync', path: '/sync', icon: SyncIcon },
      { label: 'Activity', path: '/history', icon: ActivityIcon },
      { label: 'Sync History', path: '/sync-history', icon: HistoryIcon },
      { label: 'Live Logs', path: '/logs', icon: LogsIcon },
    ],
  },
  {
    label: 'System',
    items: [
      { label: 'Settings', path: '/settings', icon: SettingsIcon },
    ],
  },
]

const sidebarClasses = computed(() => {
  const baseClasses = [
    'flex flex-col h-screen',
    'glass-sidebar',
    'transition-all duration-300',
  ]

  baseClasses.push(uiStore.sidebarCollapsed ? 'w-20' : 'w-64')

  if (!uiStore.mobileMenuOpen) {
    baseClasses.push('hidden lg:flex lg:relative lg:z-20')
  } else {
    baseClasses.push('fixed inset-y-0 left-0 z-40 lg:relative lg:z-20')
  }

  return baseClasses.join(' ')
})

const isActivePath = (path: string) => {
  if (path === '/') return route.path === '/'
  return route.path === path || route.path.startsWith(`${path}/`)
}

const navItemClasses = (path: string) => {
  const baseClasses = [
    'flex items-center gap-3 rounded-lg border px-3 py-2.5',
    'text-sm font-medium',
    'transition-colors duration-200',
  ]

  if (uiStore.sidebarCollapsed) {
    baseClasses.push('justify-center')
  }

  if (isActivePath(path)) {
    baseClasses.push('border-purple-500/30 bg-purple-500/20 text-purple-200')
  } else {
    baseClasses.push('border-transparent text-muted-foreground hover:bg-white/5 hover:text-foreground')
  }

  return baseClasses.join(' ')
}

const footerClasses = computed(() => {
  const baseClasses = [
    'rounded-lg border border-purple-500/10 bg-black/20 p-2.5',
  ]

  if (uiStore.sidebarCollapsed) {
    baseClasses.push('flex justify-center')
  }

  return baseClasses.join(' ')
})

const syncIsRunning = computed(() => (
  syncStore.isSyncing || syncStore.liveSyncStatus?.is_running || false
))

const statusDotClass = computed(() => {
  if (syncIsRunning.value) return 'h-2 w-2 flex-shrink-0 rounded-full bg-purple-400 animate-pulse'
  if (systemStore.isHealthy) return 'h-2 w-2 flex-shrink-0 rounded-full bg-green-400'
  return 'h-2 w-2 flex-shrink-0 rounded-full bg-red-400 animate-pulse'
})

const syncStatusText = computed(() => {
  if (!syncIsRunning.value) return 'Sync idle'
  const syncType = syncStore.liveSyncStatus?.sync_type
  return syncType === 'single' ? 'Syncing list' : 'Syncing all'
})

const handleNavClick = () => {
  if (isMobile.value) {
    uiStore.closeMobileMenu()
  }
}

const handleSignOut = async () => {
  if (signingOut.value) return
  signingOut.value = true
  try {
    await signOut()
  } finally {
    signingOut.value = false
  }
}

const checkMobile = () => {
  if (process.client) {
    isMobile.value = window.innerWidth < 1024
  }
}

onMounted(() => {
  checkMobile()
  if (process.client) {
    window.addEventListener('resize', checkMobile)
    systemStore.checkHealth()
    loadAuth()
  }
})

onUnmounted(() => {
  if (process.client) {
    window.removeEventListener('resize', checkMobile)
  }
})
</script>
