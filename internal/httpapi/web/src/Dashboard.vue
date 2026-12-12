<script setup lang="ts">
import { Alert as AAlert, Button as AButton, Card as ACard, Descriptions as ADescriptions, DescriptionsItem as ADescriptionsItem, Empty as AEmpty, Link as ALink, Progress as AProgress, Radio as ARadio, RadioGroup as ARadioGroup, Space as ASpace, Statistic as AStatistic, Tag as ATag } from '@arco-design/web-vue'
import { IconBarChart, IconCloud, IconLayers, IconPublic, IconSchedule, IconStorage, IconUpload } from '@arco-design/web-vue/es/icon'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { message, scopes, when, formatBytes, type Page, type RequestAPI, type Scope, type Status } from './catalog'
import { groups, defaults, label, type Fields } from './filters'

const props=defineProps<{data:Status;samples:number[];timestamps:number[];initial:Scope;api:RequestAPI;basic:boolean}>()
const emit=defineEmits<{explore:[fields:Fields]}>()
const scope=ref<Scope>(props.initial)
const loading=ref(false)
const page=ref<Page>()
const error=ref('')
let controller:AbortController|undefined
const priority=['content_type','source','language','resolution','tag','category','year','genre','codec','video_source'] as const
const keys=computed(()=>priority.filter(key=>page.value?.facets?.[key]?.length).slice(0,4))
const stat=computed(()=>[
  ['发现哈希',props.data.discovered,IconCloud],
  ['导入接收',props.data.imported,IconUpload],
  ['元数据写入行数',props.data.written,IconStorage],
  ['全部写入批次',props.data.batches,IconLayers]
] as const)
const peak=computed(()=>Math.max(...props.samples,1))
const curve=computed(()=>props.samples.map((n,i)=>(i*600/Math.max(1,props.samples.length-1))+','+(90-80*n/peak.value)).join(' '))
const routeNames:Record<string,string>={dht:'DHT',metadata:'Peer 元数据',http:'HTTP',tracker_udp:'UDP Tracker'}
const routes=computed(()=>[
  {label:'ClickHouse',value:props.data.database_ok?'直连 · 可用':'不可用'},
  {label:'公网 DHT',value:props.data.crawler_enabled?'已启用':'已关闭'},
  {label:'I2P',value:props.data.i2p_enabled?'已启用':'已关闭'},
  ...Object.entries(props.data.routes||{}).map(([key,value])=>({label:routeNames[key]||key,value})),
])
const clock=(ms:number)=>new Date(ms).toLocaleTimeString('zh-CN',{hour12:false})
async function refresh(){
  controller?.abort()
  const {signal}=controller=new AbortController()
  error.value=''
  loading.value=true
  page.value=undefined
  try{
    const result=await props.api<Page>('/api/search?facets=true&limit=1&scope='+scope.value+(props.basic?'&sort=name':''),{signal})
    if(!signal.aborted)page.value=result
  }catch(e){if(!signal.aborted)error.value=message(e)}
  finally{if(!signal.aborted)loading.value=false}
}
defineExpose({refresh})
onMounted(refresh)
onUnmounted(()=>controller?.abort())
</script>
<template>
  <div class="dashboard">
    <p class="muted">本次启动于 {{when(data.started_at)}} · 运行指标每 5 秒刷新</p>
    <div class="stat-grid">
      <ACard v-for="[name,value,icon] in stat" :key="name" :bordered="false">
        <AStatistic :title="name" :value="value||0" show-group-separator/>
        <component :is="icon"/>
      </ACard>
    </div>
    <div class="operations">
      <ACard :bordered="false">
        <template #title><ASpace><IconBarChart/>写入状态</ASpace></template>
        <div class="between"><span class="muted">每次刷新新增元数据行数</span><strong>{{samples.at(-1)?.toLocaleString()??'—'}}</strong></div>
        <div class="chart">
          <svg v-if="samples.length>1" viewBox="0 0 600 100" preserveAspectRatio="none" aria-label="最近写入趋势">
            <defs><linearGradient id="fill" x1="0" y1="0" x2="0" y2="1"><stop stop-color="#4080ff" stop-opacity=".34"/><stop offset="1" stop-color="#4080ff" stop-opacity=".02"/></linearGradient></defs>
            <polygon :points="'0,100 '+curve+' 600,100'" fill="url(#fill)"/>
            <polyline :points="curve" stroke="currentColor" stroke-width="2" fill="none" vector-effect="non-scaling-stroke"/>
          </svg>
          <span v-else class="muted">等待下一次采样</span>
        </div>
        <div v-if="timestamps.length>1" class="between muted"><span>{{clock(timestamps[0])}}</span><span>{{clock(timestamps.at(-1)!)}}</span></div>
        <ADescriptions :column="{xs:1,sm:2,md:2}" size="small">
          <ADescriptionsItem label="最近写入">{{when(data.last_write)}}</ADescriptionsItem>
          <ADescriptionsItem label="等待写入">{{data.buffered.toLocaleString()}}</ADescriptionsItem>
          <ADescriptionsItem label="WAL 占用" v-if="!basic">{{formatBytes(data.wal_bytes)}}</ADescriptionsItem>
          <ADescriptionsItem label="累计重试">{{data.retries.toLocaleString()}}</ADescriptionsItem>
        </ADescriptions>
      </ACard>
      <ACard :bordered="false">
        <template #title><ASpace><IconSchedule/>采集队列</ASpace></template>
        <ADescriptions :column="1">
          <ADescriptionsItem label="已知哈希">{{data.known.toLocaleString()}}</ADescriptionsItem>
          <ADescriptionsItem label="缓存命中">{{data.cache_hits.toLocaleString()}}</ADescriptionsItem>
          <ADescriptionsItem label="待处理">{{data.pending.toLocaleString()}}</ADescriptionsItem>
          <ADescriptionsItem label="累计失败">{{data.failed.toLocaleString()}}</ADescriptionsItem>
        </ADescriptions>
      </ACard>
      <ACard :bordered="false">
        <template #title><ASpace><IconPublic/>网络出口</ASpace></template>
        <ADescriptions :column="1" :data="routes" size="small"/>
      </ACard>
    </div>
    <ACard :bordered="false" class="breakdown" :loading="loading">
      <template #title><ASpace>索引统计<ATag v-if="page?.total!=null" color="arcoblue">{{page.total.toLocaleString()}} 项</ATag></ASpace></template>
      <template #extra>
        <ARadioGroup type="button" size="small" v-model="scope" @change="refresh">
          <ARadio v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</ARadio>
        </ARadioGroup>
      </template>
      <AAlert v-if="error" type="warning">{{error}}</AAlert>
      <AButton v-else-if="basic" @click="emit('explore',defaults(scope))">查看种子索引</AButton>
      <AEmpty v-else-if="!keys.length" description="暂无统计"/>
      <div v-else class="stat-grid">
        <section v-for="(key,i) in keys" :key="key">
          <h3>{{groups[key].label}}</h3>
          <div v-for="b in page?.facets?.[key]?.slice(0,6)" :key="b.value" class="stat-row">
            <div class="between">
              <ALink @click="emit('explore',{...defaults(scope),[key]:b.value})"><span class="truncate">{{label(key,b.value)}}</span></ALink>
              <span>{{b.count.toLocaleString()}}</span>
            </div>
            <AProgress :percent="Math.min(1,b.count/(page?.total||1))" size="small" :show-text="false" :color="['#165dff','#0fc6c2','#7b61ff','#ff9a2e'][i]"/>
          </div>
        </section>
      </div>
    </ACard>
  </div>
</template>
