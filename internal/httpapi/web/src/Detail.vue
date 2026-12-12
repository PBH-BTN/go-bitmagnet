<script setup lang="ts">
import { Alert as AAlert, Button as AButton, Descriptions as ADescriptions, Divider as ADivider, Doption as ADoption, Dropdown as ADropdown, Input as AInput, List as AList, ListItem as AListItem, Modal as AModal, Pagination as APagination, Space as ASpace, Spin as ASpin, Tag as ATag } from '@arco-design/web-vue'
import { IconCopy, IconEdit, IconFile, IconLink, IconMore, IconSearch, IconShareAlt, IconTags } from '@arco-design/web-vue/es/icon'
import { computed, ref, watch } from 'vue'
import { actions, type Action } from './actions'
import { categories, scopes, formatBytes, magnet, when, type Torrent } from './catalog'
import { content, description, label } from './filters'

const props=defineProps<{item?:Torrent;admin:boolean;basic:boolean;error:string}>()
const emit=defineEmits<{close:[];copy:[text:string];manage:[action:Action]}>()
const filtering=ref('')
const current=ref(1)
watch(filtering,()=>current.value=1)
const files=computed(()=>{
  const q=filtering.value.toLocaleLowerCase()
  return props.item?.files?.filter(f=>f.path.toLocaleLowerCase().includes(q))||[]
})
const permalink=computed(()=>location.origin+location.pathname+'#scope='+props.item?.scope+'&id='+props.item?.id)
const hashes=computed(()=>[
  ['v1',props.item?.v1],['v2',props.item?.v2],
].filter(([,hash])=>!!hash))
const metadata=computed(()=>{
  const t=props.item
  if(!t)return []
  return [
    ['内容类型',content(t).label],['文件分类',categories[t.category]?.label],['收录来源',label('source',t.source)],
    ['首次发现',when(t.first_seen)],['最近发现',when(t.last_seen)],['做种 / 下载',(t.seeders??'—')+' / '+(t.leechers??'—')],
    ['发布组',t.release_group],['IMDb ID',t.imdb_id],['TMDB ID',t.tmdb_id||''],
  ].filter(([,value])=>!!value).map(([label,value])=>({label:String(label),value:String(value)}))
})
const extras:Action[]=['reclassify','hide','block','delete']
</script>
<template>
  <AModal visible title="种子详情" title-align="start" width="min(94vw,780px)" :footer="false" @cancel="emit('close')">
    <AAlert v-if="error" type="error">{{error}}</AAlert>
    <ASpin v-else-if="!item"/>
    <div v-else class="detail">
      <h2>{{item.name}}</h2>
      <ASpace wrap>
        <ATag color="arcoblue">{{formatBytes(item.total_size)}}</ATag>
        <template v-if="!basic">
          <ATag>{{scopes[item.scope]}}</ATag><ATag v-if="item.private" color="orange">私有种子</ATag>
          <ATag v-if="item.unverified" color="orange">未校验</ATag>
          <ATag v-for="tag in item.tags" :key="tag" color="purple">{{tag}}</ATag>
        </template>
      </ASpace>
      <div v-for="[key,value] in hashes" :key="key" class="hash">
        <ATag>{{key}}</ATag><code>{{value}}</code>
        <AButton size="small" title="复制哈希" aria-label="复制哈希" @click="emit('copy',value!)"><template #icon><IconCopy/></template></AButton>
      </div>
      <ASpace wrap>
        <AButton v-if="magnet(item)" type="primary" @click="emit('copy',magnet(item))"><template #icon><IconLink/></template>复制磁力链接</AButton>
        <AButton @click="emit('copy',permalink)"><template #icon><IconShareAlt/></template>复制详情地址</AButton>
        <template v-if="admin&&!basic">
          <AButton @click="emit('manage','tags')"><template #icon><IconTags/></template>编辑标签</AButton>
          <AButton @click="emit('manage','classify')"><template #icon><IconEdit/></template>修正分类</AButton>
          <ADropdown trigger="click" @select="v=>emit('manage',v as Action)">
            <AButton title="更多操作" aria-label="更多操作"><template #icon><IconMore/></template></AButton>
            <template #content>
              <ADoption v-for="key in extras" :key="key" :value="key" :class="{destructive:key==='delete'}">{{actions[key].name}}</ADoption>
            </template>
          </ADropdown>
        </template>
      </ASpace>
      <template v-if="!basic">
        <div v-if="item.title||description(item)||item.overview||item.genres?.length" class="media">
          <h3 v-if="item.title">{{item.title}}</h3>
          <p v-if="description(item)">{{description(item)}}</p>
          <ASpace wrap v-if="item.genres?.length"><ATag v-for="name in item.genres" :key="name" color="cyan">{{name}}</ATag></ASpace>
          <p v-if="item.overview">{{item.overview}}</p>
        </div>
        <ADescriptions size="small" :column="{xs:1,sm:2,md:2,lg:3}" :data="metadata"/>
        <ADivider orientation="left">文件列表 · {{item.file_count}}</ADivider>
        <AAlert v-if="item.file_count>(item.files?.length||0)" type="info">当前仅保存 {{item.files?.length||0}} 条文件路径。</AAlert>
        <AInput v-if="(item.files?.length||0)>1" v-model="filtering" placeholder="过滤已保存的文件路径" allow-clear><template #prefix><IconSearch/></template></AInput>
        <AList v-if="item.files?.length" :data="files.slice(20*(current-1),20*current)" size="small">
          <template #item="{item:file}">
            <AListItem><div class="file"><IconFile/><span>{{file.path}}</span><span>{{formatBytes(file.size)}}</span></div></AListItem>
          </template>
        </AList>
        <APagination v-if="files.length>20" v-model:current="current" simple :page-size="20" :total="files.length"/>
      </template>
    </div>
  </AModal>
</template>
