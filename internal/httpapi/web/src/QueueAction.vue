<script setup lang="ts">
import { Alert as AAlert, Checkbox as ACheckbox, Descriptions as ADescriptions, DescriptionsItem as ADescriptionsItem, Divider as ADivider, Form as AForm, FormItem as AFormItem, InputNumber as AInputNumber, Modal as AModal, Option as AOption, Radio as ARadio, RadioGroup as ARadioGroup, Select as ASelect } from '@arco-design/web-vue'
import { computed, reactive, ref } from 'vue'
import { message, scopes, types, type RequestAPI, type Scope } from './catalog'
import { jobStates, processing, queueLabel, statuses, type BatchOptions, type Job, type JobFilter } from './jobs'
import ReprocessFields from './ReprocessFields.vue'

const props=defineProps<{
  api:RequestAPI; initial:Scope; action:'batch'|'purge'; queues:string[]; filters:JobFilter
}>()
const emit=defineEmits<{close:[];done:[text:string]}>()
const busy=ref(false)
const error=ref('')
const purging=props.action==='purge'
const batch=reactive<BatchOptions>({
  ...processing(),scope:props.initial,batch_size:100,chunk_size:10000,content_types:[],orphans:false,purge:false,
})
const purge=reactive<JobFilter>({
  queues:[...props.filters.queues],statuses:props.filters.statuses.length?[...props.filters.statuses]:['processed'],
})
const confirmed=ref(false)
const stage=ref(false)
const destructive=computed(()=>purging||batch.purge)
const button=computed(()=>stage.value?purging?'确认清理':'清理并入队':destructive.value?'核对清理范围':'提交任务')
const valid=computed(()=>{
  if(stage.value)return confirmed.value
  if(purging)return true
  return batch.batch_size>=1&&batch.batch_size<=500&&batch.chunk_size>=1&&batch.chunk_size<=1_000_000
})
const targets=computed(()=>({
  queues:purging&&purge.queues.length?purge.queues.map(queueLabel).join('、'):'全部队列',
  statuses:purging&&purge.statuses.length?purge.statuses.map(s=>statuses[s].label).join('、'):'全部状态',
}))
async function submit(){
  if(!valid.value||busy.value)return
  if(destructive.value&&!stage.value){stage.value=true;return}
  busy.value=true
  error.value=''
  const payload=purging?purge:{...batch,classifier_workflow:batch.classifier_workflow.trim(),content_types:batch.orphans?[]:batch.content_types}
  const init={method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)}
  try{
    if(purging){
      const result=await props.api<{purged:number}>('/api/jobs/purge',init)
      emit('done','已清理 '+result.purged.toLocaleString()+' 条队列记录')
    }else{
      const job=await props.api<Job>('/api/jobs/reprocess',init)
      emit('done','任务已入队 · '+job.id)
    }
  }catch(e){error.value=message(e);confirmed.value=false}
  finally{busy.value=false}
}
function close(){
  if(busy.value)return
  if(stage.value){stage.value=false;confirmed.value=false;error.value=''}
  else emit('close')
}
</script>
<template>
  <AModal visible :title="purging?'清理队列':'批量重新处理'" title-align="start" width="min(94vw,580px)"
    :ok-loading="busy" :ok-button-props="{disabled:!valid,status:destructive?'danger':'normal'}"
    :cancel-button-props="{disabled:busy}" :mask-closable="!busy" :closable="!busy" :esc-to-close="!busy"
    :ok-text="button" :cancel-text="stage?'返回修改':'取消'" @ok="submit" @cancel="close">
    <div v-if="stage" class="manage">
      <AAlert type="warning">将删除符合条件的队列记录，包含尚未执行的任务时会取消这些任务。正在运行的任务会保留。此操作不可撤销。</AAlert>
      <AAlert v-if="!purging" type="warning">新任务会永久删除匹配工作流中 delete 规则的种子记录，无法恢复。</AAlert>
      <ADescriptions :column="1" bordered size="small">
        <ADescriptionsItem label="清理范围">{{targets.queues}}</ADescriptionsItem>
        <ADescriptionsItem label="任务状态">{{targets.statuses}}</ADescriptionsItem>
        <ADescriptionsItem v-if="!purging" label="清理后入队">{{scopes[batch.scope]}} · 批量重新处理</ADescriptionsItem>
      </ADescriptions>
      <ACheckbox v-model="confirmed">我已核对范围，确认清理</ACheckbox>
    </div>
    <AForm v-else-if="purging" layout="vertical" :model="purge" :disabled="busy">
      <AFormItem label="队列">
        <ASelect multiple v-model="purge.queues" allow-clear placeholder="全部队列">
          <AOption v-for="key in queues" :key="key" :value="key">{{queueLabel(key)}}</AOption>
        </ASelect>
      </AFormItem>
      <AFormItem label="状态">
        <ASelect multiple v-model="purge.statuses" allow-clear placeholder="全部状态">
          <AOption v-for="key in jobStates" :key="key" :value="key">{{statuses[key].label}}</AOption>
        </ASelect>
      </AFormItem>
      <AAlert type="info">未选择队列或状态表示不限范围。清理对所有页生效，不会删除索引中的种子。</AAlert>
    </AForm>
    <AForm v-else layout="vertical" :model="batch" :disabled="busy">
      <AFormItem label="采集网络">
        <ARadioGroup v-model="batch.scope" type="button">
          <ARadio v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</ARadio>
        </ARadioGroup>
      </AFormItem>
      <AFormItem label="内容类型">
        <ASelect multiple v-model="batch.content_types" allow-clear :disabled="batch.orphans" placeholder="全部内容类型">
          <AOption v-for="(type,key) in types" :key="key" :value="key">{{type.label}}</AOption>
        </ASelect>
      </AFormItem>
      <ACheckbox v-model="batch.orphans">只处理缺少内容分类的种子</ACheckbox>
      <ADivider orientation="left">批次与匹配设置</ADivider>
      <div class="job-numbers">
        <AFormItem label="每批条数" extra="1 – 500">
          <AInputNumber v-model="batch.batch_size" :min="1" :max="500" :precision="0" placeholder="100"/>
        </AFormItem>
        <AFormItem label="分块条数" extra="1 – 1,000,000">
          <AInputNumber v-model="batch.chunk_size" :min="1" :max="1000000" :precision="0" placeholder="10000"/>
        </AFormItem>
      </div>
      <ReprocessFields :model-value="batch"/>
      <ADivider/>
      <ACheckbox v-model="batch.purge"><span class="destructive">入队前清理所有未运行的任务和历史记录</span></ACheckbox>
    </AForm>
    <AAlert v-if="error" type="error">{{error}}</AAlert>
  </AModal>
</template>
