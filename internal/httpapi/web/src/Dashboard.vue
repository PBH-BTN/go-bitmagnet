<script setup lang="ts">
import { computed } from 'vue'
import { Database, Files, Globe2, Layers3, Workflow, Radio, Server, Upload } from 'lucide-vue-next'
import { when, formatBytes, type Status } from './catalog'

const props=defineProps<{ data:Status; samples:number[] }>()
const stat=computed(()=>[
  ['发现哈希',props.data.discovered,Radio],
  ['导入接收',props.data.imported,Upload],
  ['元数据写入行数',props.data.written,Files],
  ['全部写入批次',props.data.batches,Layers3]
] as const)
const peak=computed(()=>Math.max(...props.samples,1))
const curve=computed(()=>props.samples.map((n,i)=> (i*600/(props.samples.length-1))+','+(92-80*n/peak.value)).join(' '))
const routeNames: Record<string,string>={dht:'DHT',metadata:'Peer 元数据',http:'HTTP',tracker_udp:'UDP Tracker'}
</script>

<template>
  <p class="uptime">本次启动于 {{when(data.started_at)}} <span>每 5 秒刷新</span></p>
  <section class="cards">
    <div v-for="[name,value,icon] in stat" :key="name" class="card total">
      <component :is="icon" />
      {{name}}<strong>{{value.toLocaleString()}}</strong>
    </div>
  </section>
  <section class="stats-grid">
    <div class="card">
      <h2><Database/> 写入状态</h2>
      <div class="chart-title"><span>每次刷新新增元数据行数</span><b>{{samples.at(-1)?.toLocaleString() ?? '—'}}</b></div>
      <div class="chart">
        <svg v-if="samples.length>1" viewBox="0 0 600 100" preserveAspectRatio="none" aria-label="最近写入趋势">
          <polygon :points="'0,100 '+curve+' 600,100'" fill="#d9f1e5" />
          <polyline :points="curve" stroke="currentColor" stroke-width="2" fill="none" vector-effect="non-scaling-stroke"/>
        </svg>
        <span v-else>等待下一次采样</span>
      </div>
      <dl>
        <dt>最近写入</dt><dd>{{when(data.last_write)}}</dd>
        <dt>等待写入</dt><dd>{{data.buffered.toLocaleString()}}</dd>
        <dt>WAL 占用</dt><dd>{{formatBytes(data.wal_bytes)}}</dd>
        <dt>累计重试</dt><dd>{{data.retries.toLocaleString()}}</dd>
      </dl>
    </div>
    <div class="stack">
      <div class="card">
        <h2><Workflow/> 采集队列</h2>
        <dl>
          <dt>已知哈希</dt><dd>{{data.known.toLocaleString()}}</dd>
          <dt>缓存命中</dt><dd>{{data.cache_hits.toLocaleString()}}</dd>
          <dt>待处理</dt><dd>{{data.pending.toLocaleString()}}</dd>
          <dt>累计失败</dt><dd>{{data.failed.toLocaleString()}}</dd>
        </dl>
      </div>
      <div class="card">
        <h2><Server/> 网络出口</h2>
        <dl>
          <dt>ClickHouse</dt><dd>{{data.database_ok?'直连 · 可用':'不可用'}}</dd>
          <dt>公网 DHT</dt><dd>{{data.crawler_enabled?'已启用':'已关闭'}}</dd>
          <dt>I2P</dt><dd>{{data.i2p_enabled?'已启用':'已关闭'}}</dd>
          <template v-for="(route,key) in data.routes" :key="key">
            <dt>{{routeNames[key] || key}}</dt><dd><Globe2/> {{route}}</dd>
          </template>
        </dl>
      </div>
    </div>
  </section>
</template>
