<script setup lang="ts">
import { Alert as AAlert, Button as AButton, Card as ACard, DatePicker as ADatePicker, Empty as AEmpty, Link as ALink, Option as AOption, Pagination as APagination, Progress as AProgress, Radio as ARadio, RadioGroup as ARadioGroup, Result as AResult, Select as ASelect, Space as ASpace, Spin as ASpin, Statistic as AStatistic } from '@arco-design/web-vue'
import { IconCheckCircle, IconClockCircle, IconCloud, IconExclamationCircle, IconHistory, IconInfoCircle, IconLayers } from '@arco-design/web-vue/es/icon'
import { computed, defineAsyncComponent, onMounted, onUnmounted, reactive, ref, shallowRef } from 'vue'
import { message, scopes, type RequestAPI, type Scope } from './catalog'
import { label } from './filters'
import { defaultQueue, filterParams, jobStates, queueLabel, statuses, type JobFilter } from './jobs'
import { events, presetRanges, steps, summarize, type Bucket, type EventType, type Range, type Step } from './metrics'
import RefreshControl from './RefreshControl.vue'

const MetricChart=defineAsyncComponent(()=>import('./MetricChart.vue'))
const props=defineProps<{api:RequestAPI;initial:Scope;queue?:boolean;filters?:JobFilter}>()
const scope=ref<Scope>(props.initial)
const preset=ref(24)
const step=ref<Step>('hour')
const begin=ref(Date.now()-steps.day)
const end=ref(Date.now())
const applied=ref<Range>()
const filters=reactive<JobFilter>({queues:[...props.filters?.queues||[]],statuses:[...props.filters?.statuses||[]]})
const sources=ref<string[]>([])
const available=ref(props.queue?[...new Set([defaultQueue,...filters.queues])]:[])
const event=ref<EventType>('all')
const presentation=ref('chart')
const raw=shallowRef<Bucket[]>([])
const detailPage=ref(1)
const summary=computed(()=>applied.value?summarize(raw.value,applied.value,!!props.queue,event.value):undefined)
const tools=ref(false)
const info=computed(()=>props.queue?
  '按实际执行时间统计任务，尚未执行的按创建时间统计。平均调度延迟仅计算已执行任务，以计划执行时间为起点。清理队列后，对应任务会从统计中移除。':
  '每个种子在每个来源下仅按最近发现时间计一次。首末发现间隔超过 1 小时归为再次发现，其余归为首次收录。同一种子可能计入多个来源。')
const rows=computed(()=>{
  const t=summary.value?.timeline
  if(!t)return []
  return t.times.map((ms,i)=>({date:utc(ms,t.step),values:t.lines.map(l=>l.values[i])})).reverse()
})
const busy=ref(false)
const error=ref('')
let controller:AbortController|undefined
function utc(ms:number,step?:Step){
  return new Date(ms).toISOString().slice(0,step==='day'?10:16).replace('T',' ')
}
function selectPreset(value:number){
  preset.value=value
  const range=presetRanges.find(p=>p.hours===value)
  if(!range)return
  step.value=range.step
  end.value=Date.now()
  begin.value=end.value-value*steps.hour
  void refresh()
}
function narrow(value:string){
  if(props.queue)filters.queues=[value]
  else sources.value=[value]
  void refresh()
}
function changeScope(){
  sources.value=[]
  available.value=[]
  void refresh()
}
async function refresh(){
  controller?.abort()
  const {signal}=controller=new AbortController()
  const stop=preset.value?Date.now():Number(end.value)
  const start=preset.value?stop-preset.value*steps.hour:Number(begin.value)
  error.value=''
  busy.value=false
  if(!Number.isFinite(start)||!Number.isFinite(stop)||start>=stop){
    error.value='请选择正确的起止时间。'
    return
  }
  if(stop-start>5000*steps[step.value]){
    error.value='统计范围超过 5,000 个时间段，请缩短范围或改用更大的时间单位。'
    return
  }
  const range={start,end:stop,step:step.value}
  const params=filterParams(filters)
  params.set('start_time',new Date(start).toISOString())
  params.set('end_time',new Date(stop).toISOString())
  params.set('bucket_duration',step.value)
  if(!props.queue){
    params.set('scope',scope.value)
    if(sources.value.length)params.set('sources',sources.value.join(','))
  }
  busy.value=true
  try{
    const path=props.queue?'/api/metrics/queue':'/api/metrics/torrents'
    const data=await props.api<{buckets:Bucket[]|null}>(path+'?'+params,{signal})
    if(signal.aborted)return
    raw.value=data.buckets||[]
    applied.value=range
    detailPage.value=1
    available.value=[...new Set([...available.value,...raw.value.map(b=>'queue' in b?b.queue:b.source)])]
  }catch(e){if(!signal.aborted)error.value=message(e)}
  finally{if(!signal.aborted)busy.value=false}
}
onMounted(refresh)
onUnmounted(()=>controller?.abort())
</script>
<template>
  <div class="console history">
    <div class="between">
      <ASpace v-if="!queue">
        <h1>历史统计</h1>
        <ARadioGroup v-model="scope" type="button" @change="changeScope">
          <ARadio v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</ARadio>
        </ARadioGroup>
      </ASpace>
      <h2 v-else>任务处理概览</h2>
      <RefreshControl :busy="busy" @refresh="refresh" :paused="!preset"/>
    </div>
    <ACard :bordered="false">
      <div class="metric-tools">
        <ASelect :model-value="preset" aria-label="统计范围" @change="v=>selectPreset(Number(v))">
          <AOption v-for="item in presetRanges" :key="item.hours" :value="item.hours">{{item.name}}</AOption>
          <AOption :value="0">自定义时间</AOption>
        </ASelect>
        <ASelect v-model="step" aria-label="统计粒度" @change="refresh">
          <AOption value="minute" :disabled="preset>5000/60">按分钟</AOption>
          <AOption value="hour">按小时</AOption>
          <AOption value="day">按天</AOption>
        </ASelect>
        <template v-if="queue">
          <ASelect v-model="filters.queues" multiple allow-clear :max-tag-count="1" placeholder="全部队列" @change="refresh">
            <AOption v-for="name in available" :key="name" :value="name">{{queueLabel(name)}}</AOption>
          </ASelect>
          <ASelect v-model="filters.statuses" multiple allow-clear :max-tag-count="1" placeholder="全部状态" @change="refresh">
            <AOption v-for="key in jobStates" :key="key" :value="key">{{statuses[key].label}}</AOption>
          </ASelect>
        </template>
        <template v-else>
          <ASelect v-model="sources" multiple allow-create allow-clear :max-tag-count="1" allow-search placeholder="全部来源" @change="refresh">
            <AOption v-for="name in available" :key="name" :value="name">{{label('source',name)}}</AOption>
          </ASelect>
          <ASelect v-model="event" aria-label="收录事件">
            <AOption v-for="(name,key) in events" :key="key" :value="key">{{name}}</AOption>
          </ASelect>
        </template>
        <AButton type="text" @click="tools=!tools"><template #icon><IconInfoCircle/></template>统计口径</AButton>
      </div>
      <div v-if="!preset" class="custom-dates">
        <span class="muted">本地时间</span>
        <ADatePicker v-model="begin" show-time value-format="timestamp" :allow-clear="false" placeholder="开始时间"/>
        <ADatePicker v-model="end" show-time value-format="timestamp" :allow-clear="false" placeholder="结束时间"/>
        <AButton type="primary" :loading="busy" @click="refresh">应用时间</AButton>
      </div>
      <AAlert v-if="tools" type="info" closable @close="tools=false">{{info}}</AAlert>
    </ACard>
    <AResult v-if="error" status="warning" title="无法获取统计" :subtitle="error">
      <template #extra><AButton @click="refresh">重新加载</AButton></template>
    </AResult>
    <ASpin v-else-if="!summary||!applied" class="empty"/>
    <template v-else>
      <div class="stat-grid metric-stats">
        <ACard v-for="([name,value],i) in summary.stats" :key="name" :bordered="false">
          <AStatistic v-if="typeof value==='number'" :title="String(name)" :value="value" show-group-separator/>
          <div v-else><div class="muted">{{name}}</div><strong>{{value}}</strong></div>
          <component :is="[IconLayers,IconCheckCircle,queue?IconExclamationCircle:IconHistory,queue?IconClockCircle:IconCloud][i]"/>
        </ACard>
      </div>
      <div class="timeline-layout">
        <ACard :bordered="false" :loading="busy">
          <template #title>{{queue?'任务状态分布':'种子收录分布'}}</template>
          <template #extra>
            <ARadioGroup v-model="presentation" type="button" size="small">
              <ARadio value="chart">图表</ARadio><ARadio value="table">数据</ARadio>
            </ARadioGroup>
          </template>
          <p class="muted">{{utc(applied.start)}} – {{utc(applied.end)}} UTC</p>
          <AEmpty v-if="!summary.total" class="empty" description="当前范围内没有匹配记录"/>
          <MetricChart v-else-if="presentation==='chart'" :timeline="summary.timeline"/>
          <template v-else>
            <div class="metrics-table">
              <table>
                <thead><tr><th>时段起点（UTC）</th><th v-for="line in summary.timeline.lines" :key="line.name">{{line.name}}</th></tr></thead>
                <tbody>
                  <tr v-for="row in rows.slice((detailPage-1)*10,detailPage*10)" :key="row.date">
                    <td>{{row.date}}</td><td v-for="(n,i) in row.values" :key="i">{{n.toLocaleString()}}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <APagination v-model:current="detailPage" simple :page-size="10" :total="rows.length"/>
          </template>
          <p class="muted">{{queue?'尚未执行的任务按创建时间统计。':'每个种子按各个来源的最近发现时间统计，首末相隔超过 1 小时视为再次发现。'}}</p>
        </ACard>
        <ACard :title="queue?'各队列任务数':'各来源收录数'" :bordered="false">
          <AEmpty v-if="!summary.groups.length" description="暂无数据"/>
          <div class="group-list">
            <div class="stat-row" v-for="(group,i) in summary.groups" :key="group.value">
              <div class="between">
                <ALink @click="narrow(group.value)"><span class="truncate" :title="group.value">{{group.label}}</span></ALink>
                <span>{{group.count.toLocaleString()}}</span>
              </div>
              <AProgress :percent="group.count/summary.total" :show-text="false" :color="['#165dff','#0fc6c2','#7b61ff','#ff9a2e'][i%4]"/>
            </div>
          </div>
        </ACard>
      </div>
    </template>
  </div>
</template>
