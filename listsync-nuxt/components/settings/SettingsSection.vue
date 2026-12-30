<template>
  <section class="glass-card rounded-xl border border-purple-500/20 p-5 sm:p-6">
    <header class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
      <div class="flex items-start gap-3 min-w-0">
        <div
          v-if="icon"
          class="mt-0.5 flex h-8 w-8 flex-shrink-0 items-center justify-center rounded-lg border border-purple-500/25 bg-purple-500/10 text-purple-300"
        >
          <component :is="icon" :size="16" />
        </div>
        <div class="min-w-0">
          <h2 class="text-base font-semibold text-foreground">{{ title }}</h2>
          <p v-if="description" class="mt-0.5 text-sm text-muted-foreground">{{ description }}</p>
        </div>
      </div>

      <div v-if="$slots.actions" class="flex flex-wrap items-center gap-2 sm:flex-shrink-0">
        <slot name="actions" />
      </div>
    </header>

    <div class="mt-5 space-y-4">
      <slot />
    </div>
  </section>
</template>

<script setup lang="ts">
import type { Component } from 'vue'

interface Props {
  title: string
  description?: string
  icon?: Component
}

defineProps<Props>()
</script>
