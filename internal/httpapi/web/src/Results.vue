<script setup lang="ts">
import { Button as AButton, Checkbox as ACheckbox, Doption as ADoption, Dropdown as ADropdown, List as AList, ListItem as AListItem, Pagination as APagination, Space as ASpace, Tag as ATag } from '@arco-design/web-vue'
import { IconArrowDown, IconArrowUp, IconDown, IconFile, IconLink, IconRight } from '@arco-design/web-vue/es/icon'
import { computed, ref, onMounted, onUnmounted } from 'vue'
import { displayHash, formatBytes, magnet, when, type Page, type Torrent } from './catalog'
import { actions, permitted, type Action } from './actions'
import { content, secondary, label, type Fields } from './filters'

const props=defineProps<{fields:Fields; data?:Page; admin:boolean; basic:boolean; offset:number; limit:number; busy:boolean; selected:Torrent[]}>()
const emit=defineEmits<{
  page:[at:number]; count:[n:number]; select:[rows:Torrent[]]; detail:[id:string]; copy:[text:string]; manage:[action:Action,rows:Torrent[]]
}>()
const canManage=computed(()=>props.admin&&!props.basic)
const rows=computed(()=>props.data?.items||[])
const selectedIDs=computed(()=>new Set(props.selected.map(t=>t.id)))
const available=computed(()=>Object.keys(actions).filter(k=>permitted(k as Action,props.selected)) as Action[])
const count=computed(()=>props.data?.total??props.offset+rows.value.length+(props.data?.has_more?1:0))
const short=window.matchMedia('(max-width:720px)')
const mobile=ref(short.matches)
const resize=()=>mobile.value=short.matches
onMounted(()=>short.addEventListener('change',resize))
onUnmounted(()=>short.removeEventListener('change',resize))
function select(t:Torrent){
  emit('select',selectedIDs.value.has(t.id)?props.selected.filter(row=>row.id!==t.id):[...props.selected,t])
}
function state(t:Torrent){
  return t.blocked?'已屏蔽':t.hidden?'已隐藏':''
}
</script>
<template>
  <div class="results" :class="{basic,editable:canManage}">
    <div v-if="canManage && selected.length" class="batch">
      <ASpace>
        <ACheckbox :model-value="selected.length===rows.length" :indeterminate="selected.length<rows.length" @change="emit('select',selected.length===rows.length?[]:rows)">已选 {{selected.length}} 项</ACheckbox>
        <AButton size="small" type="text" @click="emit('select',[])">取消</AButton>
      </ASpace>
      <ASpace wrap :size="4" v-if="!mobile">
        <AButton v-for="key in available" :key="key" :status="key==='delete'||key==='block'?'danger':'normal'" type="text" size="small" @click="emit('manage',key,selected)">
          <template #icon><component :is="actions[key].icon"/></template>{{actions[key].name}}
        </AButton>
      </ASpace>
      <ADropdown v-else trigger="click" @select="key=>emit('manage',key as Action,selected)">
        <AButton size="small" type="primary">批量操作 <IconDown/></AButton>
        <template #content><ADoption v-for="key in available" :key="key" :value="key" :class="{destructive:key==='delete'}">{{actions[key].name}}</ADoption></template>
      </ADropdown>
    </div>
    <div class="grid-row head-row">
      <ACheckbox v-if="canManage" :model-value="!!selected.length&&selected.length===rows.length" :indeterminate="!!selected.length&&selected.length<rows.length"
        aria-label="选择本页" :disabled="!rows.length||busy" @change="emit('select',selected.length===rows.length?[]:rows)"/>
      <span class="name-col">种子名称</span>
      <span class="size-col">大小</span>
      <span class="peers-col" v-if="!basic">做种 / 下载</span>
      <span class="seen-col" v-if="!basic">最近发现</span>
      <span class="actions-col">操作</span>
    </div>
    <AList :bordered="false" :loading="busy" :data="rows">
      <template #item="{item:t}">
        <AListItem :key="t.id" :class="{picked:selectedIDs.has(t.id)}">
          <div class="grid-row">
            <ACheckbox v-if="canManage" :model-value="selectedIDs.has(t.id)" :aria-label="'选择 '+t.name" @change="select(t)"/>
            <div class="title-col">
              <div class="type-icon" :class="basic?'basic-icon':t.category"><IconFile v-if="basic"/><component v-else :is="content(t).icon"/></div>
              <div class="name-col">
                <button class="item" type="button" :disabled="!!state(t)" :title="t.name" @click="emit('detail',t.id)">{{t.name}}</button>
                <div class="row-meta" v-if="!basic">
                  <ATag v-if="state(t)" size="small" :color="t.blocked?'red':'orange'">{{state(t)}}</ATag>
                  <ATag v-if="t.unverified" size="small" color="orange">未校验</ATag>
                  <ATag v-if="t.private" size="small" color="orange">私有</ATag>
                  <ATag size="small">{{content(t).label}}</ATag>
                  <ATag v-for="tag in t.tags?.slice(0,2)" :key="tag" size="small" color="arcoblue">{{tag}}</ATag>
                  <span class="truncate">{{secondary(t)}}</span>
                </div>
                <div class="row-meta hashes" v-else>
                  <code class="compact-hash">{{displayHash(t)}}</code>
                  <code v-if="t.v1" class="truncate" :title="t.v1">v1 · {{t.v1}}</code>
                  <code v-if="t.v2" class="truncate" :title="t.v2">v2 · {{t.v2}}</code>
                </div>
                <div class="compact-meta">
                  {{formatBytes(t.total_size)}}
                  <template v-if="!basic">
                    <span>{{t.file_count}} 个文件</span>
                    <span v-if="t.seeders!=null" class="up"><IconArrowUp/>{{t.seeders}}</span>
                    <span v-if="t.leechers!=null" class="down"><IconArrowDown/>{{t.leechers}}</span>
                  </template>
                </div>
              </div>
            </div>
            <div class="size-col">{{formatBytes(t.total_size)}}<div v-if="!basic" class="sub">{{t.file_count}} 个文件</div></div>
            <div v-if="!basic" class="peers-col">
              <div :class="t.seeders!=null?'up':'muted'"><IconArrowUp/> {{t.seeders??'—'}}</div>
              <div :class="t.leechers!=null?'down':'muted'"><IconArrowDown/> {{t.leechers??'—'}}</div>
            </div>
            <div class="seen-col" v-if="!basic">
              {{when(t.last_seen)}}<div class="sub truncate">{{label('source',t.source)||'—'}}</div>
            </div>
            <div class="actions-col">
              <AButton v-if="state(t)&&canManage" size="small" type="text" @click="emit('manage','restore',[t])">恢复</AButton>
              <template v-else>
                <AButton v-if="magnet(t)" type="text" size="small" title="复制磁力链接" aria-label="复制磁力链接" @click="emit('copy',magnet(t))"><template #icon><IconLink/></template></AButton>
                <AButton type="text" size="small" title="查看详情" aria-label="查看详情" @click="emit('detail',t.id)"><template #icon><IconRight/></template></AButton>
              </template>
            </div>
          </div>
        </AListItem>
      </template>
    </AList>
    <div v-if="count" class="pagination">
      <span class="muted" v-if="count>100000+limit">仅可浏览前 {{(100000+limit).toLocaleString()}} 项，请缩小筛选范围。</span>
      <APagination :current="Math.floor(offset/limit)+1" :page-size="limit" :page-size-options="[25,50,100]"
        :disabled="busy" :simple="mobile" :show-page-size="!mobile" :total="Math.min(count,100000+limit)"
        @change="n=>emit('page',(n-1)*limit)" @page-size-change="n=>emit('count',n)"/>
    </div>
  </div>
</template>
