<template>
  <header class="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
    <div class="min-w-0">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h1 class="text-2xl font-bold tracking-tight text-foreground sm:text-3xl">
          <span class="bg-gradient-to-r from-purple-300 to-purple-500 bg-clip-text text-transparent">
            {{ title }}
          </span>
        </h1>
        <slot name="badge" />
      </div>
      <p v-if="description" class="mt-1.5 text-sm text-muted-foreground sm:text-base">
        {{ description }}
      </p>
    </div>

    <div v-if="$slots.actions" class="flex flex-wrap items-center gap-2 sm:justify-end">
      <slot name="actions" />
    </div>
  </header>
</template>

<script setup lang="ts">
interface Props {
  title: string
  description?: string
}

defineProps<Props>()
</script>
