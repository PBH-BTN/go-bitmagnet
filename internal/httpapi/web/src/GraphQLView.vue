<script setup lang="ts">
import { Alert as AAlert, Button as AButton, Card as ACard, Empty as AEmpty, Input as AInput, Modal as AModal, Option as AOption, Select as ASelect, Space as ASpace, Spin as ASpin, Tag as ATag, Textarea as ATextarea } from '@arco-design/web-vue'
import { IconCode, IconCopy, IconPlayArrowFill } from '@arco-design/web-vue/es/icon'
import { Message } from '@arco-design/web-vue'
import { getOperationAST, parse, print } from 'graphql'
import { computed, onUnmounted, ref } from 'vue'
import { message, type RequestAPI } from './catalog'

const props=defineProps<{api:RequestAPI;admin:boolean;basic:boolean}>()
const examples=[
  {
    label:'搜索种子',
    query:`query Catalog($input: TorrentContentSearchQueryInput!) {
  torrentContent {
    search(input: $input) {
      totalCount
      hasNextPage
      items {
        infoHash
        torrent { name size magnetUri }
      }
    }
  }
}`,
    variables:{input:{queryString:'',limit:10}},
  },
  {
    label:'服务与工作进程',
    query:`query Server {
  version
  health { status checks { key status timestamp } }
  workers { listAll { workers { key started } } }
}`,
    variables:{},
  },
  {
    label:'查看类型与字段',
    query:`query Fields($name: String!) {
  __type(name: $name) {
    name
    fields {
      name
      args { name type { kind name ofType { name } } }
      type { kind name ofType { name } }
    }
  }
}`,
    variables:{name:'Query'},
  },
  ...(!props.basic?[{
    label:'内容分面',
    query:`query Facets($input: TorrentContentSearchQueryInput!) {
  torrentContent {
    search(input: $input) {
      totalCount
      aggregations {
        contentType { value label count }
        videoResolution { value label count }
        releaseYear { value count }
      }
    }
  }
}`,
    variables:{input:{limit:1}},
  }]:[]),
  ...(!props.basic&&props.admin?[{
    label:'队列任务',
    query:`query Jobs($input: QueueJobsQueryInput!) {
  queue {
    jobs(input: $input) {
      totalCount
      hasNextPage
      items { id queue status running createdAt ranAt processed }
    }
  }
}`,
    variables:{input:{limit:10}},
  }]:[]),
]
const query=ref(examples[0].query)
const variables=ref(JSON.stringify(examples[0].variables,null,2))
const operation=ref('')
const result=ref('')
const failed=ref(false)
const feedback=ref('')
const busy=ref(false)
const elapsed=ref(0)
const manual=ref('')
const confirm=ref('')
const changed=ref('')
const preview=computed(()=>JSON.stringify([query.value,variables.value,operation.value]))
let controller:AbortController|undefined
function example(index:number){
  query.value=examples[index].query
  variables.value=JSON.stringify(examples[index].variables,null,2)
  operation.value=result.value=feedback.value=''
}
function read(){
  const ast=parse(query.value)
  let vars
  try{vars=JSON.parse(variables.value.trim()||'{}')}
  catch{throw new Error('变量 JSON 格式有误。')}
  if(!vars||typeof vars!=='object'||Array.isArray(vars))throw new Error('变量必须是 JSON 对象。')
  return {ast,vars}
}
function format(){
  feedback.value=''
  try{
    const {ast,vars}=read()
    query.value=print(ast)
    variables.value=JSON.stringify(vars,null,2)
  }catch(e){feedback.value=message(e)}
}
async function copy(text:string){
  try{await navigator.clipboard.writeText(text);Message.success('已复制到剪贴板')}
  catch{manual.value=text}
}
function request(){
  const {ast,vars}=read()
  const operationName=operation.value.trim()
  const node=getOperationAST(ast,operationName||undefined)
  if(!node)throw new Error('请选择有效的操作名。包含多个操作时必须填写操作名。')
  const body=JSON.stringify({query:query.value,variables:vars,operationName:operationName||undefined})
  if(new TextEncoder().encode(body).length>32768)throw new Error('请求体超过 32 KiB，请缩短查询或变量。')
  return {node,body}
}
function copyBody(){
  feedback.value=''
  try{void copy(request().body)}
  catch(e){feedback.value=message(e)}
}
function run(){
  if(busy.value)return
  feedback.value=''
  try{
    const {node,body}=request()
    if(node.operation==='subscription')throw new Error('当前端点不支持订阅。')
    if(node.operation==='mutation'){
      if(props.basic||!props.admin)throw new Error('修改操作仅对完整模式的管理员开放。')
      confirm.value=body
    }else void send(body)
  }catch(e){feedback.value=message(e)}
}
async function send(body:string){
  if(!body||busy.value)return
  confirm.value=''
  const {signal}=controller=new AbortController()
  busy.value=true
  failed.value=false
  result.value=''
  changed.value=preview.value
  const start=performance.now()
  try{
    const data=await props.api<{errors?:unknown[]}>('/graphql',{
      method:'POST',headers:{'Content-Type':'application/json'},body,signal,
    })
    if(signal.aborted)return
    failed.value=!!data.errors?.length
    result.value=JSON.stringify(data,null,2)
  }catch(e){
    feedback.value=signal.aborted?'已停止等待响应。已提交的修改可能仍会生效。':message(e)
  }finally{
    elapsed.value=Math.round(performance.now()-start)
    busy.value=false
  }
}
onUnmounted(()=>controller?.abort())
</script>
<template>
  <div class="console graphql">
    <div class="between">
      <ASpace><h1>GraphQL 控制台</h1><ATag color="arcoblue">POST /graphql</ATag></ASpace>
      <span class="muted">沿用当前登录身份 · 请求上限 32 KiB</span>
    </div>
    <div class="graphql-grid">
      <ACard :bordered="false" title="编辑请求">
        <template #extra>
          <ASelect class="example" placeholder="载入示例" :disabled="busy" @change="v=>example(Number(v))">
            <AOption v-for="(ex,i) in examples" :key="i" :value="i">{{ex.label}}</AOption>
          </ASelect>
        </template>
        <div class="editor">
          <div class="between">
            <strong>查询文档</strong>
            <AButton type="text" size="small" :disabled="busy" @click="format"><template #icon><IconCode/></template>格式化</AButton>
          </div>
          <ATextarea class="query-code" v-model="query" :readonly="busy" placeholder="输入 GraphQL 查询" :textarea-attrs="{'aria-label':'查询文档',spellcheck:false}"/>
          <strong>变量（JSON）</strong>
          <ATextarea class="vars-code" v-model="variables" :readonly="busy" :textarea-attrs="{'aria-label':'查询变量',spellcheck:false}"/>
          <AInput v-model="operation" placeholder="操作名，包含多个操作时必填" allow-clear :disabled="busy"/>
          <AAlert v-if="feedback" type="error">{{feedback}}</AAlert>
          <div class="between">
            <AButton :disabled="!query.trim()" @click="copyBody"><template #icon><IconCopy/></template>复制请求体</AButton>
            <AButton v-if="busy" status="warning" @click="controller?.abort()">停止等待</AButton>
            <AButton v-else type="primary" :disabled="!query.trim()" @click="run"><template #icon><IconPlayArrowFill/></template>执行</AButton>
          </div>
        </div>
      </ACard>
      <ACard class="response" :bordered="false" title="响应">
        <template #extra>
          <AButton type="text" :disabled="!result" @click="copy(result)"><template #icon><IconCopy/></template>复制响应</AButton>
        </template>
        <ASpin v-if="busy" class="empty" tip="等待响应"/>
        <template v-else-if="result">
          <ASpace wrap>
            <ATag :color="failed?'red':'green'">{{failed?'包含错误':'执行成功'}}</ATag>
            <span class="muted">{{elapsed}} ms</span>
            <ATag v-if="preview!==changed" color="orange">输入已修改</ATag>
          </ASpace>
          <pre tabindex="0" aria-label="响应内容">{{result}}</pre>
        </template>
        <AEmpty v-else class="empty" description="点击执行后查看响应"><template #image><IconCode/></template></AEmpty>
      </ACard>
    </div>
    <AModal v-if="confirm" visible title="确认执行修改操作" width="min(94vw,550px)" ok-text="确认执行"
      :ok-button-props="{status:'danger'}" @ok="send(confirm)" @cancel="confirm=''">
      <AAlert type="warning">此操作会修改服务端数据。删除、队列清理及工作流中的 delete 规则可能造成无法恢复的更改。请先核对请求和变量。</AAlert>
      <pre>{{confirm}}</pre>
    </AModal>
    <AModal v-if="manual" visible title="手动复制" width="min(94vw,540px)" :footer="false" @cancel="manual=''">
      <ATextarea :model-value="manual" readonly :auto-size="{minRows:3,maxRows:10}" @focus="e=>(e.target as HTMLTextAreaElement).select()"/>
    </AModal>
  </div>
</template>
