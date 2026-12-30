<template>
  <div class="flex h-screen overflow-hidden bg-black relative">
    <!-- Animated Background Lines (20% opacity) -->
    <div class="app-background-lines">
      <div v-for="i in 10" :key="i" class="app-background-line" :style="{ animationDelay: `${i * 0.5}s` }"></div>
    </div>

    <!-- Sidebar -->
    <Sidebar />

    <!-- Mobile Backdrop -->
    <Transition name="fade">
      <div
        v-if="uiStore.mobileMenuOpen"
        class="fixed inset-0 z-30 bg-black/80 backdrop-blur-sm lg:hidden"
        @click="uiStore.closeMobileMenu"
      />
    </Transition>

    <!-- Main Content -->
    <div class="flex flex-col flex-1 overflow-hidden relative z-10">
      <!-- Mobile Header -->
      <header class="flex items-center justify-between border-b border-purple-500/20 px-4 py-3 lg:hidden">
        <button
          type="button"
          class="rounded-lg p-2 text-foreground transition-colors hover:bg-white/5"
          @click="uiStore.toggleMobileMenu"
          aria-label="Open menu"
        >
          <component :is="MenuIcon" :size="24" />
        </button>

        <span class="text-base font-semibold">ListSync</span>

        <div class="w-10" /> <!-- Spacer for centering -->
      </header>

      <!-- Page Content -->
      <div class="relative flex-1 overflow-y-auto custom-scrollbar floating-orbs">
        <div class="container mx-auto max-w-7xl px-4 py-6 sm:px-6 sm:py-8">
          <ErrorBoundary>
            <slot />
          </ErrorBoundary>
        </div>
      </div>
    </div>

  </div>
</template>

<script setup lang="ts">
import { Menu as MenuIcon } from 'lucide-vue-next'

const uiStore = useUIStore()

// Initialize theme on mount
onMounted(() => {
  uiStore.initTheme()
})
</script>

<style scoped>
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.3s ease;
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
</style>
