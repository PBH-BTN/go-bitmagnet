<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { X } from 'lucide-vue-next'

defineProps<{ title: string; busy?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const panel = ref<HTMLDialogElement>()
onMounted(() => panel.value?.showModal())
</script>

<template>
  <dialog ref="panel" :aria-label="title" @cancel.prevent="!busy && emit('close')" @click.self="!busy && emit('close')">
    <div class="dialog-body">
      <div class="between modal-heading">
        <h2>{{ title }}</h2>
        <button class="icon" aria-label="关闭" :disabled="busy" @click="emit('close')"><X /></button>
      </div>
      <slot />
    </div>
  </dialog>
</template>
