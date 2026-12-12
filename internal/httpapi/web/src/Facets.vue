<script setup lang="ts">
import { Badge as ABadge, Card as ACard, Checkbox as ACheckbox, Collapse as ACollapse, CollapseItem as ACollapseItem, Empty as AEmpty, Space as ASpace } from '@arco-design/web-vue'
import { IconFilter } from '@arco-design/web-vue/es/icon'
import { computed, ref, watch } from 'vue'
import { types, type Bucket, type Page } from './catalog'
import { groupKeys, groups, label, list, toggle, type Fields, type Group } from './filters'
const props=defineProps<{fields:Fields;page?:Page}>()
const emit=defineEmits<{filter:[fields:Fields]}>()
const cached=ref<Partial<Record<Group,Bucket[]>>>({})
watch(()=>props.fields.scope,()=>cached.value={})
watch(()=>props.page,page=>{
  if(!page)return
  for(const key of groupKeys){
    if(!props.fields[key])cached.value[key]=page.facets?.[key]||[]
  }
},{immediate:true})
const groupsWithData=computed(()=>groupKeys.map(key=>{
  const selected=list(props.fields[key])
  const buckets=props.page?.facets?.[key]||[]
  const values=new Set([...buckets.map(b=>b.value),...selected])
  if(selected.length && key!=='year')for(const b of cached.value[key]||[])values.add(b.value)
  if(key==='content_type' && !values.size && !props.page?.facets)for(const name in types)values.add(name)
  const counts=new Map(buckets.map(b=>[b.value,b.count]))
  return {key,selected,values:[...values].filter(Boolean).map(value=>({value,count:counts.get(value)}))}
}).filter(g=>g.values.length))
</script>
<template>
  <ACard class="facets" :bordered="false">
    <template #title><ASpace><IconFilter/>筛选条件</ASpace></template>
    <ACollapse expand-icon-position="right" :bordered="false" :default-active-key="['content_type','tag','source','resolution','category']">
      <ACollapseItem v-for="{key,selected,values} in groupsWithData" :key="key">
        <template #header><ASpace><component :is="groups[key].icon"/>{{groups[key].label}}<ABadge :count="selected.length"/></ASpace></template>
        <div class="facet-list">
          <ACheckbox v-for="{value,count} in values" :key="value" :model-value="selected.includes(value)" @change="emit('filter',toggle(fields,key,value))">
            <span class="truncate" :title="value">{{label(key,value)}}</span>
            <span class="muted">{{count?.toLocaleString()}}</span>
          </ACheckbox>
        </div>
      </ACollapseItem>
    </ACollapse>
    <AEmpty v-if="!groupsWithData.length" description="暂无分类数据"/>
  </ACard>
</template>
