<script setup lang="ts">
import { Alert as AAlert, Checkbox as ACheckbox, Select as ASelect, Option as AOption } from '@arco-design/web-vue'
import { IconBranch } from '@arco-design/web-vue/es/icon'
import type { ReprocessOptions } from './jobs'
const options=defineModel<ReprocessOptions>({required:true})
function local(enabled:boolean){
  options.value.local_search_disabled=!enabled
  if(!enabled)options.value.apis_disabled=true
}
</script>
<template>
  <div class="process-options">
    <ACheckbox :model-value="!options.local_search_disabled" @change="v=>local(!!v)">使用本地内容匹配</ACheckbox>
    <ACheckbox :model-value="!options.apis_disabled" :disabled="options.local_search_disabled" @change="v=>options.apis_disabled=!v">允许使用已配置的外部 API</ACheckbox>
    <ACheckbox v-model="options.classifier_rematch">强制重新匹配</ACheckbox>
    <ASelect :model-value="options.classifier_workflow||undefined" allow-clear allow-create allow-search
      placeholder="工作流名称，留空使用服务端配置" @change="v=>options.classifier_workflow=String(v||'').trim()">
      <template #prefix><IconBranch/></template>
      <AOption value="default">default</AOption>
      <AOption value="bitmagnet">bitmagnet</AOption>
    </ASelect>
    <AAlert type="warning">如果工作流包含 delete 规则，匹配的种子记录将被永久删除，无法恢复。提交前请核对工作流与处理范围。</AAlert>
  </div>
</template>
