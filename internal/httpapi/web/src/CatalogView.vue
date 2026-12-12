<script setup lang="ts">
import { Button as AButton, Card as ACard, Drawer as ADrawer, Empty as AEmpty, Input as AInput, Modal as AModal, Option as AOption, Popconfirm as APopconfirm, Result as AResult, Select as ASelect, Space as ASpace, Tag as ATag, Textarea as ATextarea } from '@arco-design/web-vue'
import { IconDownload, IconFilter, IconPublic, IconRefresh, IconSearch, IconSort, IconStorage } from '@arco-design/web-vue/es/icon'
import { Message } from '@arco-design/web-vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { scopes, message, type Scope, type Torrent, type Page, type RequestAPI } from './catalog'
import { defaults, list, exact, exactKeys, groupKeys, groups, toggle, label, fromHash, toParams, download, order, visibility, sizeOptions, type Fields } from './filters'
import { effectiveRows, type Action, type Operation } from './actions'
import Advanced from './Advanced.vue'
import Facets from './Facets.vue'
import Detail from './Detail.vue'
import Results from './Results.vue'
import Manage from './Manage.vue'

const props=defineProps<{admin:boolean; basic:boolean; api:RequestAPI}>()
const emit=defineEmits<{upload:[];network:[scope:Scope]}>()
const fields=ref<Fields>(defaults())
const query=ref('')
const page=ref<Page>()
const offset=ref(0)
const limit=ref(25)
const busy=ref(false)
const error=ref('')
const drawer=ref(false)
const advanced=ref(false)
const selected=ref<Torrent[]>([])
const detail=ref<Torrent>()
const detailError=ref('')
const detailID=ref('')
const manual=ref('')
const exporting=ref(false)
const operation=ref<Operation>()
const focus=ref<{focus:()=>void}>()
const filters=computed(()=>{
  const f=fields.value
  const values=groupKeys.flatMap(key=>list(f[key]).map(value=>({
    title:groups[key].label+' · '+label(key,value), fields:toggle(f,key,value),
  })))
  for(const key of exactKeys)if(f[key])values.push({title:exact[key]+' · '+f[key],fields:{...f,[key]:''}})
  if(f.files)values.push({title:'包含文件路径',fields:{...f,files:''}})
  if(f.tag_all)values.push({title:'匹配所有标签',fields:{...f,tag_all:''}})
  if(f.visibility!=='visible')values.push({title:visibility[f.visibility],fields:{...f,visibility:'visible'}})
  return values
})
const sizeOption=computed(()=>sizeOptions.findIndex(([,a,b])=>fields.value.min_size===a&&fields.value.max_size===b))
let controller:AbortController|undefined
let detailRequest:AbortController|undefined
function state(){
  const params=toParams(fields.value)
  if(offset.value)params.set('offset',String(offset.value))
  if(limit.value!==25)params.set('limit',String(limit.value))
  if(detailID.value)params.set('id',detailID.value)
  history.replaceState(null,'','#'+params)
}

async function load(skip=0){
  controller?.abort()
  const {signal}=controller=new AbortController()
  offset.value=skip
  busy.value=true
  error.value=''
  selected.value=[]
  state()
  const params=toParams(fields.value)
  params.set('limit',String(limit.value))
  params.set('offset',String(skip))
  params.set('facets','true')
  try{
    const result=await props.api<Page>('/api/search?'+params,{signal})
    if(signal.aborted)return
    if(result.total===0 && result.items.length)result.total=undefined
    page.value=result
    if(skip>0 && !result.items.length && result.total!=null && skip>=result.total){
      void load(Math.max(0,Math.floor((result.total-1)/limit.value)*limit.value))
    }
  }catch(e){
    if(!signal.aborted){error.value=message(e); page.value=undefined}
  }finally{if(!signal.aborted)busy.value=false}
}

function apply(input:Fields,skip=0){
  const f={...input}
  if(!props.admin)f.visibility='visible'
  if(props.basic){
    const sort=['name','size_desc','size_asc'].includes(f.sort)?f.sort:'name'
    fields.value={...defaults(f.scope),q:f.q,min_size:f.min_size,max_size:f.max_size,sort}
  }else fields.value=f
  emit('network',f.scope)
  query.value=f.q
  advanced.value=false
  void load(skip)
}
function reset(scope:Scope=fields.value.scope){
  page.value=undefined
  drawer.value=false
  closeDetail(false)
  apply(defaults(scope))
}
function changePage(skip:number){
  void load(skip)
  window.scrollTo(0,0)
}
function readURL(){
  closeDetail(false)
  operation.value=undefined
  drawer.value=advanced.value=false
  const params=new URLSearchParams(location.hash.slice(1))
  const n=Number(params.get('limit'))
  limit.value=[25,50,100].includes(n)?n:25
  const skip=Number(params.get('offset'))
  const id=params.get('id')
  apply(fromHash(params),Number.isInteger(skip)&&skip>0&&skip<=100000?skip:0)
  if(id && /^([a-f\d]{40}|[a-f\d]{64})$/i.test(id))void open(id)
}
async function open(id:string){
  closeDetail(false)
  detailID.value=id
  state()
  const {signal}=detailRequest=new AbortController()
  try{
    const t=await props.api<Torrent>('/api/torrents/'+id+'?scope='+fields.value.scope,{signal})
    if(!signal.aborted)detail.value=t
  }catch(e){if(!signal.aborted)detailError.value=message(e)}
}
function closeDetail(save=true){
  detailRequest?.abort()
  detail.value=undefined
  detailError.value=detailID.value=''
  if(save)state()
}
async function copy(value:string){
  try{
    await navigator.clipboard.writeText(value)
    Message.success('已复制到剪贴板')
  }catch{manual.value=value}
}
function manage(action:Action,rows:Torrent[]){
  const targets=effectiveRows(action,rows)
  if(props.admin && !props.basic && targets.length)operation.value={action,rows:targets}
}
function updated(count:number){
  const action=operation.value?.action
  operation.value=undefined
  Message.success((action==='delete'?'已删除 ':'已更新 ')+count+' 项')
  if(detailID.value){
    if(action==='hide'||action==='block'||action==='delete')closeDetail()
    else void open(detailID.value)
  }
  void load(offset.value)
}
async function exportData(){
  if(exporting.value)return
  exporting.value=true
  try{
    const data=await props.api<Blob>('/api/export?'+toParams(fields.value))
    download(data,'magnet-'+fields.value.scope+'-'+new Date().toISOString().slice(0,10))
  }catch(e){Message.error(message(e))}
  finally{exporting.value=false}
}
function shortcut(event:KeyboardEvent){
  if(event.key==='/'&&document.activeElement===document.body&&!advanced.value&&!drawer.value&&!detailID.value&&!operation.value){
    event.preventDefault()
    focus.value?.focus()
  }
}
defineExpose({readURL,reset})
onMounted(()=>{readURL(); document.addEventListener('keydown',shortcut)})
watch(()=>props.basic,()=>reset())
onUnmounted(()=>{
  controller?.abort()
  detailRequest?.abort()
  document.removeEventListener('keydown',shortcut)
})
</script>
<template>
  <ACard class="search-card" :bordered="false">
    <form class="search-form" @submit.prevent="apply({...fields,q:query.trim()})">
      <ASelect :model-value="fields.scope" size="large" class="scope" aria-label="网络" @change="value=>reset(value as Scope)">
        <template #prefix><IconPublic/></template>
        <AOption v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</AOption>
      </ASelect>
      <AInput ref="focus" v-model="query" allow-clear size="large" placeholder="搜索名称或 InfoHash" aria-label="搜索名称或 InfoHash" @clear="apply({...fields,q:''})">
        <template #prefix><IconSearch/></template>
        <template #suffix><kbd>/</kbd></template>
      </AInput>
      <AButton size="large" html-type="submit" type="primary" class="submit"><template #icon><IconSearch/></template>搜索</AButton>
      <AButton v-if="!basic" size="large" class="advanced" @click="advanced=true"><template #icon><IconFilter/></template>高级检索</AButton>
    </form>
    <ASpace v-if="filters.length" wrap class="applied">
      <ATag v-for="f in filters" :key="f.title" color="arcoblue" closable @close="apply(f.fields)">{{f.title}}</ATag>
      <AButton size="small" type="text" @click="apply({...defaults(fields.scope),q:fields.q,sort:fields.sort})">清空筛选</AButton>
    </ASpace>
  </ACard>
  <div class="library">
    <aside v-if="!basic">
      <Facets :page="page" :fields="fields" @filter="apply"/>
    </aside>
    <ACard :bordered="false" class="result-card">
      <div class="toolbar between">
        <ASpace>
          <h2>{{fields.q?'检索结果':'种子索引'}}</h2>
          <ATag color="arcoblue" v-if="page?.total!=null">{{page.total.toLocaleString()}} 项</ATag>
        </ASpace>
        <div class="controls">
          <AButton class="facet-toggle" v-if="!basic" @click="drawer=true"><template #icon><IconFilter/></template>筛选</AButton>
          <ASelect v-if="admin&&!basic" aria-label="可见状态" :model-value="fields.visibility" @change="v=>apply({...fields,visibility:v as Fields['visibility']})">
            <AOption v-for="(name,key) in visibility" :key="key" :value="key">{{name}}</AOption>
          </ASelect>
          <ASelect class="size-select" aria-label="大小筛选" :model-value="sizeOption" @change="v=>apply({...fields,min_size:sizeOptions[Number(v)][1],max_size:sizeOptions[Number(v)][2]})">
            <AOption v-if="sizeOption===-1" disabled :value="-1">自定义大小</AOption>
            <AOption v-for="([name],i) in sizeOptions" :key="i" :value="i">{{name}}</AOption>
          </ASelect>
          <ASelect class="sort-select" aria-label="结果排序" :model-value="fields.sort" @change="v=>apply({...fields,sort:v as Fields['sort']})">
            <template #prefix><IconSort/></template>
            <AOption v-for="(name,key) in basic?{name:order.name,size_desc:order.size_desc,size_asc:order.size_asc}:order" :key="key" :value="key">{{name}}</AOption>
          </ASelect>
          <AButton aria-label="刷新索引" title="刷新索引" :loading="busy" @click="load(offset)"><template #icon><IconRefresh/></template></AButton>
          <APopconfirm content="导出当前筛选结果，最多 10,000 条 NDJSON 记录。" ok-text="导出" @ok="exportData">
            <AButton title="导出 NDJSON" aria-label="导出" :disabled="!page?.items.length||busy" :loading="exporting"><template #icon><IconDownload/></template></AButton>
          </APopconfirm>
        </div>
      </div>
      <AResult v-if="error" status="warning" title="无法检索索引" :subtitle="error">
        <template #extra><ASpace><AButton @click="reset()">重置条件</AButton><AButton type="primary" @click="load(offset)">重试</AButton></ASpace></template>
      </AResult>
      <AEmpty v-else-if="!busy && !page?.items.length" class="empty">
        <template #image><IconSearch v-if="fields.q||filters.length"/><IconStorage v-else/></template>
        <template v-if="fields.q||filters.length||offset">
          <h3>未找到匹配的种子</h3>
          <AButton type="outline" @click="reset()">清除搜索与筛选</AButton>
        </template>
        <template v-else>
          <h3>{{scopes[fields.scope]}}索引暂无记录</h3>
          <p>完成元数据校验与批量写入后，刷新索引即可查看。</p>
          <AButton v-if="admin" type="primary" @click="emit('upload')">导入种子</AButton>
        </template>
      </AEmpty>
      <Results v-else :fields="fields" :data="page" :admin="admin" :basic="basic" :busy="busy"
        :selected="selected" :limit="limit" :offset="offset" @detail="open" @manage="manage" @copy="copy" @select="selected=$event"
        @page="changePage" @count="limit=$event;changePage(0)"/>
    </ACard>
  </div>
  <ADrawer v-if="drawer" visible title="筛选条件" width="min(90vw,360px)" :footer="false" @cancel="drawer=false">
    <Facets :page="page" :fields="fields" @filter="apply"/>
    <AButton type="primary" long @click="drawer=false">查看结果</AButton>
  </ADrawer>
  <Advanced v-if="advanced" :fields="{...fields,q:query}" :page="page" @close="advanced=false" @apply="apply"/>
  <Detail v-if="detailID&&!operation" :item="detail" :admin="admin" :basic="basic" :error="detailError"
    @close="closeDetail()" @copy="copy" @manage="detail&&manage($event,[detail])"/>
  <Manage v-if="operation" :api="api" :operation="operation" :suggestions="page?.facets?.tag?.map(t=>t.value)||[]"
    @close="operation=undefined" @done="updated"/>
  <AModal v-if="manual" visible title="手动复制" :footer="false" @cancel="manual=''">
    <ATextarea :model-value="manual" readonly :auto-size="{minRows:3,maxRows:8}" @focus="e=>(e.target as HTMLTextAreaElement).select()"/>
  </AModal>
</template>
