<script setup lang="ts">
import { Button as AButton, Option as AOption, Select as ASelect, Space as ASpace } from '@arco-design/web-vue'
import { IconRefresh } from '@arco-design/web-vue/es/icon'
import { onUnmounted, ref, watch } from 'vue'
const props=defineProps<{busy:boolean;paused?:boolean}>()
const emit=defineEmits<{refresh:[]}>()
const seconds=ref(0)
let id=0
watch(seconds,delay=>{
  clearInterval(id)
  if(delay)id=window.setInterval(()=>{
    if(!document.hidden&&!props.paused&&!props.busy)emit('refresh')
  },delay*1000)
})
onUnmounted(()=>clearInterval(id))
</script>
<template>
  <ASpace class="refresh">
    <ASelect v-model="seconds" aria-label="自动刷新">
      <AOption :value="0">手动刷新</AOption>
      <AOption :value="30">每 30 秒</AOption>
      <AOption :value="60">每分钟</AOption>
      <AOption :value="300">每 5 分钟</AOption>
    </ASelect>
    <AButton :loading="busy" title="立即刷新" aria-label="立即刷新" @click="emit('refresh')"><template #icon><IconRefresh/></template></AButton>
  </ASpace>
</template>
