<template>
  <router-view />
  <Toast :message="toastText(toastState.message)" :type="toastState.type" :key="toastState.message" />
  <SelectOverlay />
</template>

<script setup lang="ts">
import Toast from './components/Toast.vue'
import SelectOverlay from './components/SelectOverlay.vue'
import { toastState, toastText } from './utils/toast'
</script>
