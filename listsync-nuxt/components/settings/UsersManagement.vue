<template>
  <SettingsSection
    title="Seerr Users"
    description="Choose the default Seerr user for new lists and review synced users"
    :icon="UsersIcon"
  >
    <template #actions>
      <Button
        variant="primary"
        size="sm"
        :icon="RefreshIcon"
        :loading="usersStore.syncing"
        :disabled="usersStore.loading"
        @click="handleSyncUsers"
      >
        Sync Users
      </Button>
    </template>

    <!-- Default User Selection -->
    <div
      v-if="usersStore.users.length > 0"
      class="rounded-lg border border-purple-500/20 bg-purple-500/5 p-4"
    >
      <div class="flex items-start gap-3">
        <StarIcon :size="18" class="mt-0.5 flex-shrink-0 text-purple-300" />
        <div class="min-w-0 flex-1">
          <label for="default-seerr-user" class="block text-sm font-medium text-foreground">
            Default user for new lists
          </label>
          <p class="mt-0.5 text-xs sm:text-sm text-muted-foreground">
            New lists request content as this user by default. This can be changed per list.
          </p>

          <div class="relative mt-3">
            <select
              id="default-seerr-user"
              v-model="selectedDefaultUserId"
              :disabled="isSavingDefaultUser"
              class="w-full cursor-pointer appearance-none rounded-lg border border-purple-500/20 bg-black/40 py-2.5 pl-12 pr-10 text-sm text-foreground transition-colors focus:border-purple-400 focus:outline-none focus:ring-2 focus:ring-purple-500/50 disabled:cursor-not-allowed disabled:opacity-50"
              @change="handleDefaultUserChange"
            >
              <option
                v-for="user in usersStore.users"
                :key="user.id"
                :value="String(user.id)"
                class="bg-card"
              >
                {{ user.display_name }} (ID: {{ user.id }}){{ user.email ? ` - ${user.email}` : '' }}{{ String(user.id) === '1' ? ' - Admin' : '' }}
              </option>
            </select>

            <div class="pointer-events-none absolute left-2 top-1/2 h-8 w-8 -translate-y-1/2 overflow-hidden rounded-full border border-purple-500/30 bg-purple-500/20">
              <img
                v-if="selectedUser"
                :src="getAvatarUrl(selectedUser.avatar, selectedUser)"
                :alt="selectedUser.display_name || 'Selected user'"
                class="h-full w-full object-cover"
                @error="handleImageError"
              />
            </div>

            <div class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2">
              <ChevronDownIcon class="h-4 w-4 text-muted-foreground" />
            </div>
          </div>

          <p v-if="isSavingDefaultUser" class="mt-2 flex items-center gap-2 text-xs text-purple-300">
            <span class="h-3 w-3 animate-spin rounded-full border-2 border-purple-400 border-t-transparent" />
            Saving...
          </p>
        </div>
      </div>
    </div>

    <!-- Last Synced Info -->
    <div v-if="usersStore.lastSynced" class="flex items-center gap-2 text-sm text-muted-foreground">
      <ClockIcon class="h-4 w-4" />
      <span>Last synced: {{ formatDate(usersStore.lastSynced) }}</span>
    </div>

    <!-- Loading State -->
    <div v-if="usersStore.loading && usersStore.users.length === 0" class="flex items-center justify-center py-10">
      <div class="text-center">
        <div class="mb-3 inline-block h-7 w-7 animate-spin rounded-full border-2 border-purple-500 border-t-transparent" />
        <p class="text-sm text-muted-foreground">Loading users...</p>
      </div>
    </div>

    <!-- Error State -->
    <div
      v-else-if="usersStore.error"
      class="flex items-center gap-3 rounded-lg border border-danger/30 bg-danger/10 p-4"
    >
      <AlertCircleIcon class="h-5 w-5 flex-shrink-0 text-danger" />
      <div class="min-w-0 flex-1">
        <p class="text-sm font-medium text-danger">Error loading users</p>
        <p class="mt-0.5 break-words text-xs text-muted-foreground">{{ usersStore.error }}</p>
      </div>
      <Button variant="ghost" size="sm" @click="handleSyncUsers">
        Retry
      </Button>
    </div>

    <!-- Empty State -->
    <div v-else-if="usersStore.users.length === 0" class="py-10 text-center">
      <UsersIcon class="mx-auto mb-3 h-10 w-10 text-muted-foreground/50" />
      <p class="mb-4 text-sm text-muted-foreground">No users found</p>
      <Button variant="primary" :icon="RefreshIcon" @click="handleSyncUsers">
        Sync Users from Seerr
      </Button>
    </div>

    <!-- Users Grid -->
    <div v-else class="grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-3">
      <div
        v-for="user in usersStore.users"
        :key="user.id"
        :data-user-id="user.id"
        :data-user-name="user.display_name"
        class="flex items-center gap-3 rounded-lg border border-purple-500/20 bg-purple-500/5 p-3 transition-colors hover:border-purple-500/40"
      >
        <div class="h-11 w-11 flex-shrink-0 overflow-hidden rounded-full border border-purple-500/30 bg-purple-500/20">
          <img
            :src="getAvatarUrl(user.avatar, user)"
            :alt="user.display_name"
            class="h-full w-full object-cover"
            @error="handleImageError"
          />
        </div>

        <div class="min-w-0 flex-1">
          <p class="truncate text-sm font-semibold text-foreground">
            {{ user.display_name }}
          </p>
          <p v-if="user.email" class="truncate text-xs text-muted-foreground">
            {{ user.email }}
          </p>
          <p class="mt-0.5 text-xs text-muted-foreground">
            ID: {{ user.id }}
          </p>
        </div>

        <span
          v-if="user.id === '1'"
          class="inline-flex flex-shrink-0 items-center gap-1 rounded-md border border-purple-500/30 bg-purple-500/20 px-2 py-1 text-xs font-medium text-purple-200"
        >
          <ShieldIcon class="h-3 w-3" />
          Admin
        </span>
      </div>
    </div>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  RefreshCw as RefreshIcon,
  Users as UsersIcon,
  Clock as ClockIcon,
  AlertCircle as AlertCircleIcon,
  Shield as ShieldIcon,
  Star as StarIcon,
  ChevronDown as ChevronDownIcon,
} from 'lucide-vue-next'
import { useUsersStore } from '~/stores/users'

interface Props {
  seerrUrl?: string | null
  defaultUserId?: string | null
}

const props = withDefaults(defineProps<Props>(), {
  seerrUrl: null,
  defaultUserId: null,
})

const emit = defineEmits<{
  'update:default-user': [userId: string]
}>()

const { showSuccess, showError } = useToast()
const usersStore = useUsersStore()
const api = useApiService()

const selectedDefaultUserId = ref<string>(props.defaultUserId || '1')
const isSavingDefaultUser = ref(false)

const selectedUser = computed(() => {
  if (!selectedDefaultUserId.value) return null
  return usersStore.users.find(user => String(user.id) === String(selectedDefaultUserId.value))
})

watch(
  () => props.defaultUserId,
  (value) => {
    if (value && value !== selectedDefaultUserId.value) {
      selectedDefaultUserId.value = value
    }
  }
)

onMounted(async () => {
  await usersStore.fetchUsers()

  // Users are normally populated during setup. If the list is empty, sync once.
  if (usersStore.users.length === 0 && !usersStore.error) {
    const shouldAutoSync = !usersStore.lastSynced ||
      (new Date().getTime() - new Date(usersStore.lastSynced).getTime() > 60000)

    if (shouldAutoSync) {
      await handleSyncUsers()
    }
  }
})

const handleSyncUsers = async () => {
  try {
    const result = await usersStore.syncUsers()
    showSuccess('Users synced', `Synced ${result.count} user${result.count !== 1 ? 's' : ''} from Seerr`)
  } catch (error: any) {
    showError('Sync failed', error.message || 'Failed to sync users from Seerr')
  }
}

const handleDefaultUserChange = async () => {
  if (!selectedDefaultUserId.value) return

  const previous = props.defaultUserId || '1'
  isSavingDefaultUser.value = true

  try {
    await api.updateConfig({
      overseerr_user_id: selectedDefaultUserId.value,
    })
    emit('update:default-user', selectedDefaultUserId.value)
    showSuccess('Default user updated', 'New lists will use this Seerr user.')
  } catch (error: any) {
    showError('Save failed', error.message || 'Failed to save default user')
    selectedDefaultUserId.value = previous
  } finally {
    isSavingDefaultUser.value = false
  }
}

const formatDate = (date: Date | string) => {
  const d = typeof date === 'string' ? new Date(date) : date
  return d.toLocaleString()
}

const cleanSeedForInitials = (text: string): string => {
  if (!text) return 'User'
  const cleaned = text.replace(/[^a-zA-Z0-9\s]/g, '').trim()
  if (cleaned.length > 0) return cleaned
  const firstChar = text.match(/[a-zA-Z0-9]/)
  return firstChar ? firstChar[0].toUpperCase() : 'User'
}

const getDiceBearAvatar = (seed: string): string => {
  const cleanSeed = cleanSeedForInitials(seed)
  const encodedSeed = encodeURIComponent(cleanSeed)
  return `https://api.dicebear.com/7.x/initials/svg?seed=${encodedSeed}&backgroundColor=9333ea`
}

const getAvatarUrl = (avatar: string | null | undefined, user: { id: string; display_name: string }): string => {
  if (avatar) {
    if (avatar.startsWith('/api/images/proxy')) return avatar
    if (avatar.startsWith('http://') || avatar.startsWith('https://')) return avatar
    if (props.seerrUrl && avatar.startsWith('/')) {
      return `${props.seerrUrl.replace(/\/$/, '')}${avatar}`
    }
  }

  const seed = user.display_name || user.id || 'user'
  return getDiceBearAvatar(seed)
}

const handleImageError = (event: Event) => {
  const img = event.target as HTMLImageElement
  const userCard = img.closest('[data-user-id]')
  const seed = userCard?.getAttribute('data-user-name') ||
    userCard?.getAttribute('data-user-id') ||
    'user'
  img.src = getDiceBearAvatar(seed)
}
</script>
