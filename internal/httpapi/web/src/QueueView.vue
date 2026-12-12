<script setup lang="ts">
import { Alert as AAlert, Badge as ABadge, Button as AButton, Card as ACard, Descriptions as ADescriptions, DescriptionsItem as ADescriptionsItem, Drawer as ADrawer, Empty as AEmpty, Link as ALink, List as AList, ListItem as AListItem, Option as AOption, Pagination as APagination, Radio as ARadio, RadioGroup as ARadioGroup, Result as AResult, Select as ASelect, Space as ASpace, Tag as ATag, TypographyText as ATypographyText } from '@arco-design/web-vue'
import { IconBarChart, IconDelete, IconExclamationCircle, IconOrderedList, IconPlus, IconRight, IconSortAscending, IconSortDescending } from '@arco-design/web-vue/es/icon'
import { Message } from '@arco-design/web-vue'
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { message, when, type RequestAPI, type Scope } from './catalog'
import {
  defaultQueue, filterParams, jobStates, pretty, queueLabel, statuses, type Job, type JobFilter, type JobPage, type JobStatus,
} from './jobs'
import RefreshControl from './RefreshControl.vue'
import QueueAction from './QueueAction.vue'
import MetricsView from './MetricsView.vue'

const props=defineProps<{initial:Scope;api:RequestAPI;enabled?:boolean}>()
const view=ref('list')
const filters=reactive<JobFilter>({queues:[],statuses:[]})
const sort=ref('created_at')
const descending=ref(true)
const jobs=ref<JobPage>()
const current=ref(1)
const limit=ref(25)
const error=ref('')
const busy=ref(false)
const selected=ref<Job>()
const action=ref<'batch'|'purge'>()
const compact=window.matchMedia('(max-width:720px)')
const mobile=ref(compact.matches)
const resize=()=>mobile.value=compact.matches
const queues=ref([defaultQueue])
const counts=computed(()=>{
  const totals=Object.fromEntries((jobs.value?.facets?.status||[]).map(b=>[b.value,b.count]))
  return jobStates.map(key=>({key,...statuses[key],count:totals[key]??0}))
})
let controller:AbortController|undefined
async function load(index=1){
  controller?.abort()
  const {signal}=controller=new AbortController()
  current.value=index
  busy.value=true
  error.value=''
  const params=filterParams(filters)
  params.set('offset',String((index-1)*limit.value))
  params.set('limit',String(limit.value))
  params.set('sort',sort.value)
  params.set('descending',String(descending.value))
  try{
    const result=await props.api<JobPage>('/api/jobs?'+params,{signal})
    if(signal.aborted)return
    const last=Math.ceil(result.total/limit.value)
    if(index>1&&index>last){void load(Math.max(1,last));return}
    jobs.value=result
    queues.value=[...new Set([...queues.value,...(result.facets?.queue||[]).map(b=>b.value)])]
  }catch(e){
    if(!signal.aborted){jobs.value=undefined;error.value=message(e)}
  }finally{if(!signal.aborted)busy.value=false}
}
function toggle(key:JobStatus){
  filters.statuses=filters.statuses.includes(key)?filters.statuses.filter(s=>s!==key):[...filters.statuses,key]
  void load()
}
function submitted(text:string){
  if(action.value==='batch'){
    filters.statuses=[]
    filters.queues=[]
    sort.value='created_at'
    descending.value=true
  }
  action.value=undefined
  Message.success(text)
  void load()
}
function reset(){
  filters.queues=[]
  filters.statuses=[]
  void load()
}
onMounted(()=>{void load();compact.addEventListener('change',resize)})
onUnmounted(()=>{controller?.abort();compact.removeEventListener('change',resize)})
</script>
<template>
  <div class="console queue">
    <div class="between">
      <ASpace>
        <h1>任务队列</h1>
        <ABadge v-if="enabled!=null" :status="enabled?'success':'warning'" :text="enabled?'处理器运行中':'处理器未启用'"/>
      </ASpace>
      <ASpace v-if="view==='list'">
        <AButton status="danger" @click="action='purge'"><template #icon><IconDelete/></template>清理队列</AButton>
        <AButton type="primary" :disabled="!enabled" @click="action='batch'"><template #icon><IconPlus/></template>批量重新处理</AButton>
      </ASpace>
    </div>
    <AAlert v-if="enabled===false" type="warning">队列处理器未启用。当前可以查询和清理任务，无法投递新任务。</AAlert>
    <div class="between">
      <ARadioGroup v-model="view" type="button" size="large">
        <ARadio value="list"><IconOrderedList/> 任务列表</ARadio>
        <ARadio value="metrics"><IconBarChart/> 队列统计</ARadio>
      </ARadioGroup>
      <RefreshControl v-if="view==='list'" :busy="busy" :paused="!!action||!!selected" @refresh="load(current)"/>
    </div>
    <MetricsView v-if="view==='metrics'" queue :api="api" :initial="initial" :filters="filters"/>
    <template v-else>
      <div class="stat-grid status-grid">
        <ACard v-for="s in counts" :key="s.key" :bordered="false" :class="{selected:filters.statuses.includes(s.key)}" hoverable>
          <AButton type="text" long :aria-pressed="filters.statuses.includes(s.key)" :aria-label="'筛选'+s.label" @click="toggle(s.key)">
            <span><ATag :color="s.color">{{s.label}}</ATag><strong>{{jobs?s.count.toLocaleString():'—'}}</strong></span>
          </AButton>
        </ACard>
      </div>
      <ACard class="result-card" :bordered="false">
        <div class="toolbar between">
          <ASpace><h2>任务记录</h2><ATag v-if="jobs" color="arcoblue">{{jobs.total.toLocaleString()}} 项</ATag></ASpace>
          <div class="query-tools">
            <ASelect class="queue-filter" v-model="filters.queues" multiple allow-clear :max-tag-count="1" placeholder="全部队列" @change="load()">
              <AOption v-for="q in queues" :key="q" :value="q">{{queueLabel(q)}}</AOption>
            </ASelect>
            <ASelect v-model="filters.statuses" multiple allow-clear :max-tag-count="1" placeholder="全部状态" @change="load()">
              <AOption v-for="s in counts" :key="s.key" :value="s.key">{{s.label}}</AOption>
            </ASelect>
            <ASpace :size="4">
              <ASelect v-model="sort" aria-label="任务排序" @change="load()">
                <AOption value="created_at">创建时间</AOption>
                <AOption value="ran_at">执行时间</AOption>
                <AOption value="priority">优先级</AOption>
              </ASelect>
              <AButton :title="descending?'改为升序':'改为降序'" :aria-label="descending?'改为升序':'改为降序'" @click="descending=!descending;load()">
                <template #icon><IconSortDescending v-if="descending"/><IconSortAscending v-else/></template>
              </AButton>
            </ASpace>
            <AButton v-if="filters.queues.length||filters.statuses.length" type="text" @click="reset">清空筛选</AButton>
          </div>
        </div>
        <AResult v-if="error" status="warning" title="无法读取队列" :subtitle="error">
          <template #extra><AButton type="primary" @click="load(current)">重试</AButton></template>
        </AResult>
        <template v-else>
          <div class="job-grid head-row">
            <span>队列 / 任务 ID</span><span>状态</span><span>已处理</span><span>重试 / 上限</span><span>优先级</span><span>创建时间</span><span>执行时间</span><span>详情</span>
          </div>
          <AList :data="jobs?.items||[]" :bordered="false" :loading="busy">
            <template #empty><AEmpty v-if="!busy" class="empty" :description="filters.queues.length||filters.statuses.length?'当前筛选下没有任务':'暂无任务记录'"/></template>
            <template #item="{item:job}">
              <AListItem :key="job.id">
                <div class="job-grid">
                  <div class="job-name">
                    <ALink @click="selected=job">{{queueLabel(job.queue)}}</ALink>
                    <div class="sub truncate" :title="job.id">{{job.id}}</div>
                  </div>
                  <div class="job-state">
                    <ATag :color="job.running?'cyan':statuses[job.status as JobStatus]?.color">{{job.running?'执行中':statuses[job.status as JobStatus]?.label||job.status}}</ATag>
                  </div>
                  <span><small>已处理 </small>{{job.processed.toLocaleString()}}</span>
                  <span><small>重试 </small>{{job.retries}} / {{job.max_retries}}</span>
                  <span><small>优先级 </small>{{job.priority}}</span>
                  <span><small>创建 </small>{{when(job.created_at)}}</span>
                  <span><small>执行 </small>{{when(job.ran_at)}}</span>
                  <AButton type="text" size="small" :aria-label="'查看任务 '+job.id" @click="selected=job"><template #icon><IconRight/></template></AButton>
                  <div v-if="job.error" class="job-error truncate" :title="job.error"><IconExclamationCircle/> {{job.error}}</div>
                </div>
              </AListItem>
            </template>
          </AList>
          <div v-if="jobs?.total" class="pagination">
            <span v-if="jobs.total>100000+limit" class="muted">结果较多，请缩小筛选范围。</span>
            <APagination :current="current" :page-size="limit" :total="Math.min(jobs.total,100000+limit)" :simple="mobile" :disabled="busy"
              :show-page-size="!mobile" :page-size-options="[25,50,100]" @change="load" @page-size-change="n=>{limit=n;load()}"/>
          </div>
        </template>
      </ACard>
    </template>
    <ADrawer v-if="selected" visible title="任务详情" width="min(96vw,560px)" :footer="false" @cancel="selected=undefined">
      <div class="job-detail">
        <ADescriptions :column="1" bordered size="small">
          <ADescriptionsItem label="任务 ID"><ATypographyText copyable>{{selected.id}}</ATypographyText></ADescriptionsItem>
          <ADescriptionsItem label="队列">{{selected.queue}}</ADescriptionsItem>
          <ADescriptionsItem label="状态">{{selected.running?'执行中':statuses[selected.status].label}}</ADescriptionsItem>
          <ADescriptionsItem label="优先级">{{selected.priority}}</ADescriptionsItem>
          <ADescriptionsItem label="已处理条数">{{selected.processed.toLocaleString()}}</ADescriptionsItem>
          <ADescriptionsItem label="重试 / 上限">{{selected.retries}} / {{selected.max_retries}}</ADescriptionsItem>
          <ADescriptionsItem label="创建时间">{{when(selected.created_at)}}</ADescriptionsItem>
          <ADescriptionsItem label="计划执行">{{when(selected.run_after)}}</ADescriptionsItem>
          <ADescriptionsItem label="实际执行">{{when(selected.ran_at||'')}}</ADescriptionsItem>
        </ADescriptions>
        <AAlert v-if="selected.error" type="error">{{selected.error}}</AAlert>
        <h3>任务参数</h3>
        <pre><ATypographyText copyable>{{pretty(selected.payload)}}</ATypographyText></pre>
      </div>
    </ADrawer>
    <QueueAction v-if="action" :action="action" :api="api" :initial="initial" :queues="queues" :filters="filters"
      @done="submitted" @close="action=undefined"/>
  </div>
</template>
