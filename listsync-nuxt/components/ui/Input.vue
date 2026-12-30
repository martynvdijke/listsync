<template>
  <div class="w-full">
    <!-- Label -->
    <label v-if="label" :for="inputId" class="mb-1.5 block text-sm font-medium text-foreground">
      {{ label }}
      <span v-if="required" class="text-danger" aria-hidden="true">*</span>
    </label>

    <!-- Input Container -->
    <div class="relative">
      <!-- Icon (left) -->
      <div v-if="icon" class="absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground pointer-events-none">
        <component :is="icon" :size="18" />
      </div>

      <!-- Input Field -->
      <input
        :id="inputId"
        :name="name"
        :type="type"
        :value="modelValue"
        :placeholder="placeholder"
        :disabled="disabled"
        :required="required"
        :readonly="readonly"
        :min="min"
        :max="max"
        :step="step"
        :inputmode="inputmode"
        :autocomplete="autocomplete"
        :aria-invalid="error ? 'true' : undefined"
        :aria-describedby="(helperText || error) ? helperId : undefined"
        :class="inputClasses"
        @input="handleInput"
        @blur="handleBlur"
        @focus="handleFocus"
      />

      <!-- Clear Button -->
      <button
        v-if="clearable && modelValue && !disabled && !readonly"
        type="button"
        class="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground transition-colors"
        aria-label="Clear input"
        @click="handleClear"
      >
        <component :is="XIcon" :size="16" />
      </button>
    </div>

    <!-- Helper Text / Error -->
    <p v-if="helperText || error" :id="helperId" :class="helperClasses" class="mt-1.5 text-xs sm:text-sm">
      {{ error || helperText }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { X as XIcon } from 'lucide-vue-next'
import type { Component } from 'vue'

interface Props {
  modelValue?: string | number
  id?: string
  name?: string
  label?: string
  placeholder?: string
  type?: 'text' | 'email' | 'password' | 'number' | 'url' | 'search' | 'tel'
  disabled?: boolean
  readonly?: boolean
  required?: boolean
  error?: string
  helperText?: string
  icon?: Component
  clearable?: boolean
  autocomplete?: string
  min?: number | string
  max?: number | string
  step?: number | string
  inputmode?: 'text' | 'numeric' | 'decimal' | 'url' | 'search' | 'email' | 'tel'
}

const props = withDefaults(defineProps<Props>(), {
  type: 'text',
  disabled: false,
  readonly: false,
  required: false,
  clearable: false,
  autocomplete: 'off',
})

const emit = defineEmits<{
  'update:modelValue': [value: string | number]
  blur: [event: FocusEvent]
  focus: [event: FocusEvent]
}>()

const inputId = computed(() => props.id || `input-${Math.random().toString(36).slice(2, 11)}`)
const helperId = computed(() => `${inputId.value}-help`)

const handleInput = (event: Event) => {
  const target = event.target as HTMLInputElement
  emit('update:modelValue', target.value)
}

const handleBlur = (event: FocusEvent) => {
  emit('blur', event)
}

const handleFocus = (event: FocusEvent) => {
  emit('focus', event)
}

const handleClear = () => {
  emit('update:modelValue', '')
}

const inputClasses = computed(() => {
  const baseClasses = [
    'w-full rounded-lg',
    'h-11 sm:h-10',
    'bg-black/40 backdrop-blur-sm',
    'border transition-colors duration-200',
    'text-base sm:text-sm',
    'text-foreground placeholder:text-muted-foreground/60',
    'focus:outline-none focus:ring-2 focus:ring-purple-500/50 focus:ring-offset-0',
    'hover:border-purple-500/40',
    'disabled:opacity-50 disabled:cursor-not-allowed',
    'px-3.5 py-2',
    'touch-manipulation',
  ]

  if (props.icon) {
    baseClasses.push('pl-10')
  }

  if (props.clearable && props.modelValue) {
    baseClasses.push('pr-10')
  }

  if (props.error) {
    baseClasses.push('border-danger focus:ring-danger/40 focus:border-danger')
  } else {
    baseClasses.push('border-purple-500/20 focus:border-purple-400')
  }

  return baseClasses.join(' ')
})

const helperClasses = computed(() => {
  return props.error
    ? 'text-danger'
    : 'text-muted-foreground'
})
</script>
