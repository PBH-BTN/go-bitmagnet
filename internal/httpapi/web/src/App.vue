<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Activity, AlertCircle, ArrowDown, ArrowUp, ChevronLeft, ChevronRight, Check, Copy, Database,
  File, FilterX, Globe, KeyRound, Library, LogOut, Magnet, RefreshCw, Search, UploadCloud, X } from 'lucide-vue-next'
import mark from './mark.svg'
import { categories, scopes, when, formatBytes, displayHash, magnet, message, type Page,
  type Status, type Scope, type Torrent, type Category, type Receipt } from './catalog'
import Dashboard from './Dashboard.vue'
import Modal from './Modal.vue'
import Upload from './Upload.vue'

const status=ref<Status>()
const badStatus=ref(false)
const tab=ref<'catalog'|'status'>('catalog')
const token=ref(sessionStorage.getItem('mh.token')||'')
const auth=ref(false)
const secret=ref('')
const authError=ref('')
const upload=ref(false)
const category=ref<Category>('')
const scope=ref<Scope>('public')
const search=ref('')
const committed=ref('')
const sort=ref('latest')
const size=ref('')
const busy=ref(false)
const error=ref('')
const results=ref<Page>()
const recent=ref<number[]>([])
const offset=ref(0)
const limit=25
const detail=ref<Torrent>()
const detailOpen=ref(false)
const detailError=ref('')
const copied=ref('')
const manual=ref('')
const queryBox=ref<HTMLInputElement>()
const filters=[
  ['不限大小',''],['小于 100 MiB','0:104857599'],['100 MiB 至 1 GiB','104857600:1073741823'],
  ['1 至 10 GiB','1073741824:10737418239'],['10 GiB 及以上','10737418240:']
]
let resetCopy=0, interval=0, requestID=0, detailID=0, epoch=0
let checking=false

function logout() {
  epoch++
  requestID++
  token.value=''
  sessionStorage.removeItem('mh.token')
  auth.value=true
  upload.value=false
  closeDetail()
  results.value=undefined
  committed.value=''
  search.value=''
  scope.value='public'
  category.value=''
  size.value=''
  sort.value='latest'
  tab.value='catalog'
  status.value=undefined
  recent.value=[]
  manual.value=''
}

async function api<T>(url:string, init: RequestInit = {}):Promise<T>{
  const head=new Headers(init.headers)
  if (token.value) head.set('Authorization','Bearer '+token.value)
  const version=epoch
  let response
  try { response=await fetch(url,{...init,headers:head,signal:AbortSignal.timeout(init.method==='POST'?120000:20000)}) }
  catch { throw new Error('连接服务失败，请检查网络后重试') }
  if (version!==epoch) throw new Error('会话已结束')
  if (response.status===401){
    logout()
    throw new Error('API 令牌无效')
  }
  const payload=await response.json() as T & Receipt
  if (version!==epoch) throw new Error('会话已结束')
  if (!response.ok && !(init.method==='POST' && payload.accepted!==undefined)) {
    throw new Error(payload.error || '请求失败 ('+response.status+')')
  }
  return payload
}

async function poll(){
  if (checking || auth.value || document.hidden) return
  checking=true
  try{
    const fresh=await api<Status>('/api/status')
    if (status.value && status.value.started_at===fresh.started_at && !badStatus.value) {
      recent.value=[...recent.value.slice(-59),Math.max(0,fresh.written-status.value.written)]
    } else recent.value=[]
    status.value=fresh
    badStatus.value=false
  }catch{badStatus.value=true}
  finally{checking=false}
}

async function login(){
  if (!secret.value.trim()) return
  token.value=secret.value.trim()
  authError.value=''
  try{
    status.value=await api<Status>('/api/status')
    sessionStorage.setItem('mh.token',token.value)
    secret.value=''
    auth.value=false
    badStatus.value=false
    await load()
  }catch(e){authError.value=message(e)}
}

async function load(skip=0) {
  if(auth.value)return
  const id=++requestID
  busy.value=true
  error.value=''
  offset.value=skip
  const [min,max]=size.value.split(':')
  const query=new URLSearchParams({scope:scope.value,q:committed.value,sort:sort.value,limit:String(limit),
    offset:String(skip),category:category.value, min_size:min||'',max_size:max||''})
  try{
    const page=await api<Page>('/api/search?'+query)
    if(id===requestID) results.value=page
  }catch(e){if(id===requestID) error.value=message(e)}
  finally{if(id===requestID)busy.value=false}
}

function submit(){
  committed.value=search.value.trim()
  void load()
}

function clear(){
  search.value=''
  size.value=''
  category.value=''
  sort.value='latest'
  submit()
}

function closeDetail(){
  detailID++
  detail.value=undefined
  detailOpen.value=false
  detailError.value=''
  manual.value=''
  copied.value=''
}

async function openDetail(row:Torrent){
  const id=++detailID
  detailOpen.value=true
  try{
    const record=await api<Torrent>('/api/torrents/'+encodeURIComponent(row.id)+'?scope='+row.scope)
    if(id===detailID)detail.value=record
  }catch(e){if(id===detailID)detailError.value=message(e)}
}

async function copy(text:string){
  try{
    await navigator.clipboard.writeText(text)
    copied.value=text
    clearTimeout(resetCopy)
    resetCopy=window.setTimeout(()=>copied.value='',1800)
  }catch{manual.value=text}
}
function shortcut(e:KeyboardEvent){
  if(e.key==='/' && !upload.value && !detailOpen.value && !auth.value && e.target===document.body){
    e.preventDefault()
    queryBox.value?.focus()
  }
}
onMounted(async()=>{
  interval=window.setInterval(poll,5000)
  document.addEventListener('keydown',shortcut)
  document.addEventListener('visibilitychange',poll)
  await poll()
  if(!auth.value) await load()
})
onUnmounted(()=>{
  clearInterval(interval)
  clearTimeout(resetCopy)
  document.removeEventListener('keydown',shortcut)
  document.removeEventListener('visibilitychange',poll)
})
</script>

<template>
  <div v-if="auth" class="login">
    <form class="card" @submit.prevent="login">
      <img :src="mark" alt="" width="44" height="44"/>
      <h1>MagnetHarvester</h1>
      <p>使用服务端配置的 API 令牌访问索引。</p>
      <input type="password" v-model="secret" placeholder="API 令牌" aria-label="API 令牌" autocomplete="current-password" required />
      <p v-if="authError" class="danger" role="alert">{{authError}}</p>
      <button class="primary"><KeyRound/> 登录</button>
    </form>
  </div>
  <template v-else>
    <header>
      <div class="shell mast">
        <div class="brand"><img :src="mark" alt="" width="35" height="35"/>MagnetHarvester</div>
        <nav>
          <button :class="{active:tab==='catalog'}" @click="tab='catalog'"><Library/> 种子索引</button>
          <button :class="{active:tab==='status'}" @click="tab='status'; poll()"><Activity/> 运行状态</button>
        </nav>
        <div class="connection" :class="{offline:badStatus||status && !status.database_ok}">
          <span></span>{{badStatus?'服务离线':!status?'连接中':status.database_ok?'ClickHouse 已连接':'数据库离线'}}
        </div>
        <button v-if="token" class="icon" aria-label="退出登录" title="退出登录" @click="logout"><LogOut/></button>
      </div>
    </header>
    <main class="shell">
      <div class="heading between">
        <h1>{{tab==='catalog'?'种子索引':'运行状态'}}</h1>
        <button v-if="tab==='catalog'" class="primary" @click="upload=true"><UploadCloud /> 导入种子</button>
        <button v-else class="outline" @click="poll"><RefreshCw/> 刷新</button>
      </div>
      <template v-if="tab==='status'">
        <p v-if="badStatus" role="alert" class="feedback warning"><AlertCircle/>服务连接中断，实时数据暂不可用。</p>
        <Dashboard v-if="status" :data="status" :samples="recent"/>
      </template>
      <template v-else>
        <form class="searchbar" @submit.prevent="submit">
          <label><Globe/><select v-model="scope" aria-label="搜索网络" @change="submit">
            <option v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</option>
          </select></label>
          <Search/>
          <input ref="queryBox" v-model="search" placeholder="搜索种子名称或完整哈希" aria-label="搜索种子名称或完整哈希"/>
          <button v-if="search" type="button" class="icon" aria-label="清空搜索" @click="search='';submit()"><X/></button>
          <kbd v-else>/</kbd>
          <button class="primary">搜索</button>
        </form>
        <div class="toolbar between">
          <div class="categories" aria-label="分类">
            <button v-for="(item,key) in categories" :key="key" :aria-pressed="key===category" @click="category=key; submit()">{{item.label}}</button>
          </div>
          <div class="options">
            <select v-model="size" aria-label="筛选大小" @change="submit">
              <option v-for="[name,value] in filters" :key="value" :value="value">{{name}}</option>
            </select>
            <select v-model="sort" aria-label="排序" @change="submit">
              <option value="latest">最近发现</option><option value="size_desc">从大到小</option>
              <option value="size_asc">从小到大</option><option value="name">名称排序</option>
            </select>
            <button class="outline icon" title="刷新索引" aria-label="刷新索引" :disabled="busy" @click="load(offset)"><RefreshCw :class="{spin:busy}"/></button>
          </div>
        </div>
        <div class="catalog card" :aria-busy="busy">
          <div v-if="busy" class="empty"><RefreshCw class="spin"/>查询中…</div>
          <div v-else-if="error" class="empty" role="alert"><AlertCircle/><h2>{{error}}</h2><button class="outline" @click="load(offset)">重新查询</button></div>
          <div v-else-if="!results?.items.length" class="empty">
            <template v-if="committed || category || size || offset">
              <FilterX/><h2>未找到匹配的种子</h2><button class="outline" @click="clear">清除搜索与筛选</button>
            </template>
            <template v-else>
              <div class="empty-art"><Database/><Search/></div>
              <h2>{{scopes[scope]}}索引暂无数据</h2>
              <p>{{(scope==='public'?status?.crawler_enabled:status?.i2p_enabled)?'采集已开启，首批数据写入后可刷新查看。':'导入种子文件，或在服务端启用采集。'}}</p>
              <button class="outline" @click="upload=true"><UploadCloud/> 选择导入内容</button>
            </template>
          </div>
          <template v-else>
            <div class="row labels"><span>名称</span><span>大小</span><span>文件数</span><span>做种 / 下载</span><span>最近发现</span><span>磁力</span></div>
            <article v-for="t in results.items" :key="t.id" class="row">
              <button class="item" @click="openDetail(t)">
                <span class="file-icon" :class="t.category"><component :is="categories[t.category]?.icon || File" /></span>
                <span class="item-meta">
                  <strong :title="t.name">{{t.name}}</strong>
                  <small>{{categories[t.category]?.label || '其他'}}<span>·</span><code>{{displayHash(t)}}</code><span v-if="t.private">私有</span></small>
                </span>
              </button>
              <span class="bytes">{{formatBytes(t.total_size)}}</span>
              <span class="count">{{t.file_count.toLocaleString()}}</span>
              <span class="health"><ArrowUp/>{{t.seeders??'—'}}<ArrowDown/>{{t.leechers??'—'}}</span>
              <time>{{when(t.last_seen)}}</time>
              <button v-if="magnet(t)" class="icon link" :aria-label="copied===magnet(t)?'已复制':'复制磁力链接'" title="复制磁力链接" @click="copy(magnet(t))">
                <Check v-if="copied===magnet(t)"/><Magnet v-else/>
              </button>
              <span v-else class="unavailable">—</span>
            </article>
            <div class="between pagination">
              <span>第 {{offset+1}} – {{offset+results.items.length}} 项</span>
              <div class="options">
                <button class="outline" :disabled="!offset" @click="load(offset-limit)"><ChevronLeft/> 上一页</button>
                <button class="outline" :disabled="!results.has_more || offset>=100000" @click="load(offset+limit)">下一页 <ChevronRight/></button>
              </div>
            </div>
          </template>
        </div>
      </template>
    </main>
    <Upload v-if="upload" :api="api" :initial="scope" @close="upload=false" @imported="scope=$event;clear()"/>
    <Modal v-if="detailOpen" title="种子详情" @close="closeDetail">
      <p v-if="detailError" role="alert">{{detailError}}</p>
      <p v-else-if="!detail">正在加载…</p>
      <template v-else>
        <h3>{{detail.name}}</h3>
        <div class="facts">
          <b>{{scopes[detail.scope]}}</b>
          <span>{{categories[detail.category]?.label}}</span>
          <span>{{formatBytes(detail.total_size)}}</span>
          <span>{{detail.file_count.toLocaleString()}} 个文件</span>
          <span v-if="detail.private">私有种子</span>
        </div>
        <div v-for="(hash,key) in {v1:detail.v1,v2:detail.v2}" :key="key">
          <div v-if="hash" class="digest"><b>{{key}}</b><code>{{hash}}</code>
            <button class="icon" :aria-label="'复制 '+key+' 哈希'" @click="copy(hash)"><Check v-if="copied===hash"/><Copy v-else/></button>
          </div>
        </div>
        <dl>
          <dt>首次发现</dt><dd>{{when(detail.first_seen)}}</dd>
          <dt>最近发现</dt><dd>{{when(detail.last_seen)}}</dd>
          <dt>来源</dt><dd>{{detail.source||'—'}}</dd>
          <dt>做种 / 下载（估计）</dt><dd>{{detail.seeders??'—'}} / {{detail.leechers??'—'}}</dd>
        </dl>
        <h4>文件列表 <span v-if="(detail.files?.length || 0) < detail.file_count">仅保留前 {{detail.files?.length||0}} 项</span></h4>
        <ul class="files">
          <li v-for="(file,index) in detail.files" :key="index"><File/><span>{{file.path}}</span><b>{{formatBytes(file.size)}}</b></li>
        </ul>
        <div v-if="magnet(detail)" class="actions"><button class="primary" @click="copy(magnet(detail))"><Magnet/> {{copied===magnet(detail)?'已复制':'复制磁力链接'}}</button></div>
      </template>
    </Modal>
    <Modal v-if="manual" title="手动复制" @close="manual=''"><textarea readonly :value="manual" @focus="($event.target as HTMLTextAreaElement).select()"></textarea></Modal>
  </template>
</template>
