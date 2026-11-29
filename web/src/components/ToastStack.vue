<script setup>
import { toasts } from '../toast'
</script>

<template>
  <div class="toasts" aria-live="polite" aria-atomic="false">
    <div
      v-for="toast in toasts"
      :key="toast.id"
      class="toast"
      :class="{ 'toast--error': toast.type === 'error' }"
    >
      {{ toast.message }}
    </div>
  </div>
</template>
