<script setup lang="ts">
import { Alert as AAlert, Input as AInput, Modal as AModal, Option as AOption, Radio as ARadio, RadioGroup as ARadioGroup, Select as ASelect, Space as ASpace, Tag as ATag } from '@arco-design/web-vue'
import { IconTags } from '@arco-design/web-vue/es/icon'
import { computed, ref } from 'vue'
import { categories, displayHash, message, scopes, types, type RequestAPI } from './catalog'
import { actions, type Operation } from './actions'
import { list } from './filters'
import { processing } from './jobs'
import ReprocessFields from './ReprocessFields.vue'

const props=defineProps<{ api:RequestAPI; operation:Operation; suggestions:string[] }>()
const emit=defineEmits<{ close:[]; done:[count:number] }>()
const {action,rows}=props.operation
const meta=actions[action]
const category=ref('')
const contentType=ref('')
const method=ref('add_tags')
const reprocess=ref(processing())
const raw=ref('')
const busy=ref(false)
const error=ref('')
const confirming=ref(false)
const confirmation=ref('')
const confirmText='删除 '+rows.length+' 项'
const disabled=computed(()=>{
  if(action==='delete')return confirming.value&&confirmation.value.trim()!==confirmText
  if(action==='tags')return method.value!=='set_tags'&&!tags.value.length
  return action==='classify'&&!category.value&&!contentType.value
})
const tags=computed(()=>[...new Set(list(raw.value.replaceAll('，',',')))])
const known=computed(()=>[...new Set([...rows.flatMap(t=>t.tags||[]),...props.suggestions])].slice(0,30))
function select(value:string) {
  raw.value=(tags.value.includes(value)?tags.value.filter(t=>t!==value):[...tags.value,value]).join(', ')
}
async function submit(){
  if(busy.value||disabled.value)return
  if(action==='delete'&&!confirming.value){confirming.value=true;return}
  busy.value=true
  error.value=''
  try {
    if(action==='tags' && (tags.value.length>64 || tags.value.some(t=>new TextEncoder().encode(t).length>96))){
      throw new Error('每次最多编辑 64 个标签，每个标签最多 96 字节。')
    }
    const payload={
      scope:rows[0].scope,ids:rows.map(t=>t.id),
      action:action==='tags'?method.value:action,
      ...(action==='classify'?{category:category.value,content_type:contentType.value}:{}),
      ...(action==='tags'?{tags:tags.value}:{}),
      ...(action==='reclassify'?{reprocess:reprocess.value}:{}),
    }
    const data=await props.api<{updated:number}>('/api/manage',{
      method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)
    })
    emit('done',data.updated)
  }catch(e){error.value=message(e); confirmation.value=''}
  finally{busy.value=false}
}
</script>

<template>
  <AModal visible :title="meta.name" width="min(94vw,530px)" :mask-closable="!busy" :closable="!busy" :esc-to-close="!busy"
    :cancel-button-props="{disabled:busy}" :ok-loading="busy" @cancel="emit('close')" @ok="submit"
    :ok-text="action==='delete'?confirming?'永久删除':'继续确认':'确定'"
    :ok-button-props="{status:action==='block'||action==='delete'?'danger':'normal',disabled}">
    <div class="manage">
      <strong>{{scopes[rows[0].scope]}} · {{rows.length===1?rows[0].name:'当前选中的 '+rows.length+' 项'}}</strong>
      <template v-if="action==='delete'">
        <AAlert type="error">{{meta.text}}</AAlert>
        <ol v-if="rows.length>1" class="delete-targets">
          <li v-for="row in rows" :key="row.id">{{row.name}} <code>{{displayHash(row)}}</code></li>
        </ol>
        <code v-else>{{rows[0].v1||rows[0].v2||rows[0].id}}</code>
        <template v-if="confirming">
          <label for="delete-confirm">请输入「{{confirmText}}」以确认永久删除。</label>
          <AInput v-model="confirmation" :input-attrs="{id:'delete-confirm',autocomplete:'off'}" :disabled="busy" placeholder="输入确认文字"/>
        </template>
      </template>
      <template v-else-if="action==='tags'">
        <ARadioGroup v-model="method" type="button">
          <ARadio value="add_tags">添加</ARadio><ARadio value="remove_tags">移除</ARadio><ARadio value="set_tags">覆盖</ARadio>
        </ARadioGroup>
        <AInput v-model="raw" placeholder="输入标签，用逗号分隔" allow-clear><template #prefix><IconTags/></template></AInput>
        <ASpace wrap>
          <ATag v-for="name in known" :key="name" checkable :checked="tags.includes(name)" @check="select(name)">{{name}}</ATag>
        </ASpace>
        <AAlert v-if="method==='set_tags'" type="warning">{{tags.length?'这会覆盖所有原有标签。':'这会清除所有标签。'}}</AAlert>
      </template>
      <p v-else>{{meta.text}}</p>
      <ReprocessFields v-if="action==='reclassify'" v-model="reprocess"/>
      <template v-if="action==='classify'">
        <ASelect v-model="category" placeholder="选择文件分类" allow-clear>
          <template v-for="(entry,value) in categories" :key="value">
            <AOption v-if="value" :value="value">{{entry.label}}</AOption>
          </template>
        </ASelect>
        <ASelect v-model="contentType" placeholder="选择内容类型" allow-clear>
          <AOption v-for="(entry,value) in types" :key="value" :value="value">{{entry.label}}</AOption>
        </ASelect>
      </template>
      <AAlert v-if="error" type="error">{{error}}</AAlert>
    </div>
  </AModal>
</template>
