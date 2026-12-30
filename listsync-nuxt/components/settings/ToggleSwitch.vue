<template>
  <div class="flex items-center gap-3">
    <button
      type="button"
      role="switch"
      :aria-checked="modelValue"
      :aria-label="ariaLabel"
      :disabled="disabled"
      class="relative inline-flex h-6 w-11 flex-shrink-0 items-center rounded-full border transition-colors duration-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-purple-400 focus-visible:ring-offset-2 focus-visible:ring-offset-black disabled:cursor-not-allowed disabled:opacity-50"
      :class="modelValue
        ? 'border-purple-400 bg-purple-500'
        : 'border-white/20 bg-white/10'"
      @click="toggle"
    >
      <span
        class="inline-block h-4 w-4 rounded-full bg-white shadow transition-transform duration-200"
        :class="modelValue ? 'translate-x-6' : 'translate-x-1'"
        aria-hidden="true"
      />
    </button>
    <span v-if="label" class="text-sm text-muted-foreground">{{ label }}</span>
  </div>
</template>

<script setup lang="ts">
interface Props {
  modelValue: boolean
  label?: string
  ariaLabel?: string
  disabled?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  disabled: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

const toggle = () => {
  if (props.disabled) return
  emit('update:modelValue', !props.modelValue)
}
</script>
