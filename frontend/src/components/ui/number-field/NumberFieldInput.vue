<script setup lang="ts">
import type { HTMLAttributes } from 'vue'
import { cn } from '@/lib/utils'
import { NumberFieldInput } from 'reka-ui'

const props = defineProps<{
  class?: HTMLAttributes['class']
}>()

// On iOS the settings sheet opening can auto-focus this input and pop up the
// numeric keyboard, covering the rest of the settings. Keep it unfocusable via
// keyboard input; the +/- steppers remain usable.
function blurInput(event: FocusEvent) {
  ;(event.target as HTMLInputElement | null)?.blur()
}
</script>

<template>
  <NumberFieldInput
    data-slot="input"
    inputmode="none"
    @focus="blurInput"
    :class="cn('flex h-9 w-full rounded-md border border-input bg-transparent py-1 text-sm text-center shadow-sm transition-colors placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50', props.class)"
  />
</template>
