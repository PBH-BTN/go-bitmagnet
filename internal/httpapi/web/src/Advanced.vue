<script setup lang="ts">
import { Alert as AAlert, Checkbox as ACheckbox, Divider as ADivider, Form as AForm, FormItem as AFormItem, Input as AInput, Modal as AModal, Select as ASelect } from '@arco-design/web-vue'
import { IconSearch } from '@arco-design/web-vue/es/icon'
import { computed, reactive, ref } from 'vue'
import { categories, types, type Page } from './catalog'
import { exact, exactKeys, groupKeys, groups, label, list, type Fields, type Group } from './filters'

const props=defineProps<{fields:Fields;page?:Page}>()
const emit=defineEmits<{close:[]; apply:[fields:Fields]}>()
const form=reactive({...props.fields})
const error=ref('')
const groupsToShow=groupKeys.filter(key=>key!=='year')
const choices=computed(()=>{
  const options={} as Record<Group,{label:string;value:string}[]>
  for(const key of groupsToShow){
    const values=new Set([
      ...(key==='category'?Object.keys(categories):key==='content_type'?Object.keys(types):[]),
      ...(props.page?.facets?.[key]||[]).map(b=>b.value),
      ...list(form[key]),
    ])
    options[key]=[...values].filter(Boolean).map(value=>({label:label(key,value),value}))
  }
  return options
})
function apply(){
  const f={...form,q:form.q.trim()}
  for(const key of [...exactKeys,'year'] as const){
    f[key]=form[key].trim()
    if(f[key] && key!=='imdb_id' && !/^\d+$/.test(f[key])){
      error.value=(key==='year'?'年份':exact[key])+'须为非负整数'
      return
    }
  }
  if(f.imdb_id&&!/^tt\d+$/.test(f.imdb_id)){error.value='IMDb ID 示例为 tt1234567'; return}
  if(f.min_size && Number(f.max_size)>0 && BigInt(f.min_size)>BigInt(f.max_size)){
    error.value='最大字节数不能小于最小字节数'
    return
  }
  emit('apply',f)
}
</script>
<template>
  <AModal visible title="高级检索" width="min(94vw,740px)" ok-text="应用筛选" @cancel="emit('close')" @ok="apply">
    <AForm :model="form" layout="vertical" @submit-success="apply">
      <AFormItem label="关键词">
        <AInput v-model="form.q" allow-clear placeholder="名称或 InfoHash"><template #prefix><IconSearch/></template></AInput>
      </AFormItem>
      <ACheckbox :model-value="!!form.files" @change="v=>form.files=v?'true':''">同时检索文件路径</ACheckbox>
      <ACheckbox :model-value="!!form.tag_all" @change="v=>form.tag_all=v?'true':''">匹配所有指定标签</ACheckbox>
      <ADivider orientation="left">分类与媒体</ADivider>
      <div class="field-grid">
        <AFormItem v-for="key in groupsToShow" :key="key" :label="groups[key].label">
          <ASelect :model-value="list(form[key])" allow-clear allow-search
            multiple :allow-create="key!=='category'&&key!=='content_type'" :max-tag-count="2"
            :options="choices[key]" :placeholder="key==='category'||key==='content_type'?'可多选':'选择或输入后回车'"
            @change="v=>form[key]=Array.isArray(v)?v.join(','):String(v||'')"/>
        </AFormItem>
      </div>
      <div class="field-grid">
        <AFormItem label="年份"><AInput v-model="form.year" placeholder="如 2024" allow-clear/></AFormItem>
        <AFormItem v-for="key in exactKeys" :key="key" :label="exact[key]">
          <AInput v-model="form[key]" :placeholder="key==='imdb_id'?'tt1234567':'不限'" allow-clear/>
        </AFormItem>
      </div>
      <AAlert v-if="error" type="error">{{error}}</AAlert>
    </AForm>
  </AModal>
</template>
