<script setup lang="ts">
import { Alert as AAlert, Badge as ABadge, Button as AButton, Card as ACard, Form as AForm, FormItem as AFormItem, Input as AInput, InputPassword as AInputPassword, Layout as ALayout, LayoutContent as ALayoutContent, LayoutHeader as ALayoutHeader, Space as ASpace, Spin as ASpin, TabPane as ATabPane, Tabs as ATabs, Tag as ATag, TypographyTitle as ATypographyTitle } from '@arco-design/web-vue'
import { IconApps, IconBarChart, IconCode, IconDashboard, IconLock, IconOrderedList, IconPoweroff, IconRefresh, IconSafe, IconUpload, IconUser } from '@arco-design/web-vue/es/icon'
import { computed, defineAsyncComponent, onMounted, onUnmounted, reactive, ref } from 'vue'
import mark from './mark.svg'
import { message, type Scope, type Status, type Session, type Receipt } from './catalog'
import { defaults, toParams, type Fields } from './filters'
import Dashboard from './Dashboard.vue'
import CatalogView from './CatalogView.vue'
import Upload from './Upload.vue'

const MetricsView=defineAsyncComponent(()=>import('./MetricsView.vue'))
const QueueView=defineAsyncComponent(()=>import('./QueueView.vue'))
const GraphQLView=defineAsyncComponent(()=>import('./GraphQLView.vue'))

const account=ref<Session>({authenticated:false,role:'',token_enabled:true,password_enabled:false})
const basic=computed(()=>(status.value?.mode || account.value.mode)==='basic')
const admin=computed(()=>account.value.role==='admin')
const status=ref<Status>()
const badStatus=ref(false)
const token=ref(sessionStorage.getItem('mh.token')||'')
const credentials=reactive({username:'',password:'',secret:''})
const loginMode=ref('token')
const authError=ref('')
const checking=ref(false)
const ready=ref(false)
const upload=ref(false)
const recent=ref<number[]>([])
const samplesAt=ref<number[]>([])
const scope=ref<Scope>('public')
const catalog=ref<InstanceType<typeof CatalogView>>()
const dashboard=ref<InstanceType<typeof Dashboard>>()
type Route='catalog'|'status'|'history'|'queue'|'graphql'
const active=ref<Route>('catalog')
let lastCatalog=''
let interval=0, epoch=0, legacy=false

function resetSession(clearLocation:boolean) {
  epoch++
  token.value=''
  credentials.secret=''
  credentials.password=''
  sessionStorage.removeItem('mh.token')
  account.value={...account.value,authenticated:false,role:''}
  upload.value=false
  scope.value='public'
  status.value=undefined
  recent.value=[]
  samplesAt.value=[]
  if(clearLocation){
    active.value='catalog'
    lastCatalog=''
    history.replaceState(null,'',location.pathname)
  }
}

async function api<T>(url:string, init:RequestInit={}):Promise<T>{
  const head=new Headers(init.headers)
  if(token.value)head.set('Authorization','Bearer '+token.value)
  const version=epoch
  const deadline=AbortSignal.timeout(init.method==='POST'||url.startsWith('/api/export?')?120000:25000)
  let response
  try {
    response=await fetch(url,{...init,headers:head,signal:init.signal?AbortSignal.any([deadline,init.signal]):deadline})
  } catch {throw new Error('连接服务失败，请检查网络后重试')}
  if(version!==epoch)throw new Error('会话已结束')
  if(response.status===401){
    if(account.value.authenticated)resetSession(false)
    throw new Error('登录凭据无效或会话已过期')
  }
  if(response.ok && url.startsWith('/api/export?')){
    const data=await response.blob()
    if(version!==epoch)throw new Error('会话已结束')
    return data as T
  }
  const payload=await response.json().catch(()=>{throw new Error('服务返回了无效响应 ('+response.status+')')}) as T & Receipt
  if(version!==epoch)throw new Error('会话已结束')
  if(!response.ok && !(init.method==='POST' && payload.accepted!==undefined))throw new Error(payload.error || '请求失败 ('+response.status+')')
  return payload
}

async function poll(){
  if(checking.value || !account.value.authenticated || document.hidden)return
  checking.value=true
  try{
    const fresh=await api<Status>('/api/status')
    if(status.value && status.value.started_at===fresh.started_at && !badStatus.value){
      recent.value=[...recent.value.slice(-59),Math.max(0,fresh.written-status.value.written)]
      samplesAt.value=[...samplesAt.value.slice(-59),Date.now()]
    } else {recent.value=[]; samplesAt.value=[]}
    status.value=fresh
    badStatus.value=false
  }catch{badStatus.value=true}
  finally{checking.value=false}
}

async function authenticate(initial=false){
  if(checking.value)return
  checking.value=true
  authError.value=''
  const password=!initial && loginMode.value==='password'
  if(!initial)token.value=password?'':credentials.secret.trim()
  try{
    if(!legacy){
      const response=await fetch('/api/session',{
        method:password?'POST':'GET',signal:AbortSignal.timeout(15000),
        headers:password?{'Content-Type':'application/json'}:token.value?{Authorization:'Bearer '+token.value}:{},
        body:password?JSON.stringify({username:credentials.username.trim(),password:credentials.password}):undefined
      })
      legacy=response.status===404
      if(!legacy){
        if(!response.ok)throw new Error(response.status===401?'登录信息有误':'无法验证会话，请稍后重试')
        const result=await response.json() as Session
        account.value=result
        if(initial && result.password_enabled)loginMode.value='password'
        if(!result.authenticated){
          if(!initial)throw new Error('登录信息有误')
          resetSession(false)
          return
        }
      }
    }
    if(legacy){
      status.value=await api<Status>('/api/status')
      account.value={authenticated:true,role:'admin',password_enabled:false,token_enabled:!!token.value}
    }
    if(token.value)sessionStorage.setItem('mh.token',token.value)
    else sessionStorage.removeItem('mh.token')
    credentials.password=''
    credentials.secret=''
    badStatus.value=false
  }catch(e){
    resetSession(false)
    if(!initial||!legacy)authError.value=message(e)
  }finally{
    checking.value=false
    ready.value=true
    if(account.value.authenticated){
      handleBack()
      if(!status.value)void poll()
    }
  }
}

async function logout(){
  const cookie=!legacy && account.value.password_enabled
  resetSession(true)
  if(!cookie)return
  checking.value=true
  try{
    const response=await fetch('/api/session',{method:'DELETE',signal:AbortSignal.timeout(15000)})
    if(!response.ok)throw new Error()
  }catch{authError.value='未能注销服务端会话，请检查连接或清除此站点的 Cookie。'}
  finally{checking.value=false}
}

function show(route:Exclude<Route,'catalog'>) {
  if(active.value===route)return
  if(active.value==='catalog')lastCatalog=location.hash
  history.pushState(null,'','#'+route)
  active.value=route
  if(route==='status'||route==='queue')void poll()
}
function showCatalog(fields?:Fields) {
  if(!fields && active.value==='catalog')return
  history.pushState(null,'',fields?'#'+toParams(fields):lastCatalog||location.pathname)
  active.value='catalog'
  if(fields)scope.value=fields.scope
}
function handleBack() {
  if(location.hash==='#status')active.value='status'
  else if(location.hash==='#graphql')active.value='graphql'
  else if(!basic.value&&location.hash==='#history')active.value='history'
  else if(!basic.value&&admin.value&&location.hash==='#queue')active.value='queue'
  else {
    active.value='catalog'
    catalog.value?.readURL()
  }
}
function imported(network:Scope) {
  if(active.value==='catalog')catalog.value?.reset(network)
  else showCatalog(defaults(network))
}
onMounted(()=>{
  interval=window.setInterval(poll,5000)
  document.addEventListener('visibilitychange',poll)
  window.addEventListener('popstate',handleBack)
  void authenticate(true)
})
onUnmounted(()=>{
  clearInterval(interval)
  document.removeEventListener('visibilitychange',poll)
  window.removeEventListener('popstate',handleBack)
})
</script>

<template>
  <div v-if="!ready" class="login"><ASpin :size="32"/></div>
  <div v-else-if="!account.authenticated" class="login">
    <ACard :bordered="false">
      <div class="brand"><img :src="mark" alt="" width="40" height="40"/>MagnetHarvester</div>
      <ATypographyTitle :heading="5">登录种子索引</ATypographyTitle>
      <ATabs v-if="account.password_enabled && account.token_enabled" v-model:active-key="loginMode" @change="authError=''">
        <ATabPane key="password" title="账号密码"/><ATabPane key="token" title="API 令牌"/>
      </ATabs>
      <AForm :model="credentials" layout="vertical" size="large" @submit-success="authenticate()">
        <template v-if="loginMode==='password'">
          <AFormItem label="用户名" field="username" required>
            <AInput v-model="credentials.username" placeholder="用户名" autocomplete="username"><template #prefix><IconUser/></template></AInput>
          </AFormItem>
          <AFormItem label="密码" field="password" required>
            <AInputPassword v-model="credentials.password" placeholder="密码" autocomplete="current-password"><template #prefix><IconLock/></template></AInputPassword>
          </AFormItem>
        </template>
        <AFormItem v-else label="API 令牌" field="secret" required>
          <AInputPassword v-model="credentials.secret" placeholder="API 令牌" autocomplete="off"><template #prefix><IconSafe/></template></AInputPassword>
        </AFormItem>
        <AAlert v-if="authError" type="error" class="login-error">{{authError}}</AAlert>
        <AButton type="primary" html-type="submit" long :loading="checking">登录</AButton>
      </AForm>
    </ACard>
  </div>
  <ALayout v-else>
    <ALayoutHeader>
      <div class="shell mast">
        <div class="brand"><img :src="mark" alt="" width="34" height="34"/>MagnetHarvester</div>
        <ASpace class="nav" :size="4">
          <AButton :type="active==='catalog'?'secondary':'text'" @click="showCatalog()"><template #icon><IconApps/></template>种子索引</AButton>
          <AButton :type="active==='status'?'secondary':'text'" @click="show('status')"><template #icon><IconDashboard/></template>运行状态</AButton>
          <AButton v-if="!basic" :type="active==='history'?'secondary':'text'" @click="show('history')"><template #icon><IconBarChart/></template>历史统计</AButton>
          <AButton v-if="!basic&&admin" :type="active==='queue'?'secondary':'text'" @click="show('queue')"><template #icon><IconOrderedList/></template>任务队列</AButton>
          <AButton class="graphql-btn" :type="active==='graphql'?'secondary':'text'" title="GraphQL 控制台" aria-label="GraphQL" @click="show('graphql')"><template #icon><IconCode/></template>GraphQL</AButton>
        </ASpace>
        <ABadge class="health" :status="badStatus||status&&!status.database_ok?'danger':status?'success':'processing'"
          :text="badStatus?'服务离线':!status?'连接中':status.database_ok?'ClickHouse 已连接':'数据库离线'"/>
        <ATag v-if="basic" color="arcoblue">基本模式</ATag>
        <ATag v-if="!admin" color="purple">只读</ATag>
        <AButton v-if="admin" class="upload-btn" type="primary" @click="upload=true"><template #icon><IconUpload/></template>导入种子</AButton>
        <AButton v-if="account.password_enabled||account.token_enabled" aria-label="退出登录" title="退出登录" @click="logout"><template #icon><IconPoweroff/></template></AButton>
      </div>
    </ALayoutHeader>
    <ALayoutContent>
      <div class="shell">
        <template v-if="active==='status'">
          <div class="between heading">
            <h1>运行状态</h1>
            <AButton :loading="checking" @click="poll();dashboard?.refresh()"><template #icon><IconRefresh/></template>刷新</AButton>
          </div>
          <AAlert v-if="badStatus" type="warning">服务连接中断，实时数据暂不可用。</AAlert>
          <Dashboard v-if="status" ref="dashboard" :data="status" :samples="recent" :timestamps="samplesAt" :initial="scope" :api="api" :basic="basic" @explore="showCatalog"/>
        </template>
        <MetricsView v-else-if="active==='history'&&!basic" :initial="scope" :api="api"/>
        <GraphQLView v-else-if="active==='graphql'" :api="api" :admin="admin" :basic="basic"/>
        <QueueView v-else-if="active==='queue'&&admin&&!basic" :initial="scope" :api="api" :enabled="status?.processor_enabled"/>
        <CatalogView v-else ref="catalog" :admin="admin" :basic="basic" :api="api" @upload="upload=true" @network="scope=$event"/>
      </div>
    </ALayoutContent>
    <Upload v-if="upload && admin" :api="api" :initial="scope" :basic="basic" :status="status" @close="upload=false" @imported="imported"/>
  </ALayout>
</template>
