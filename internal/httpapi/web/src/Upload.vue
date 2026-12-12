<script setup lang="ts">
import { Alert as AAlert, Button as AButton, ButtonGroup as AButtonGroup, Checkbox as ACheckbox, Modal as AModal, Option as AOption, Select as ASelect, Textarea as ATextarea, Upload as AUpload } from '@arco-design/web-vue'
import { computed, ref, watch } from 'vue'
import type { FileItem } from '@arco-design/web-vue'
import { scopes, message, type Receipt, type RequestAPI, type Scope, type Status } from './catalog'

const props=defineProps<{api:RequestAPI;initial:Scope;basic:boolean;status?:Status}>()
const emit=defineEmits<{close:[];imported:[scope:Scope]}>()
const scope=ref(props.initial)
const raw=ref('')
const busy=ref(false)
const receipt=ref<Receipt>()
const files=ref<FileItem[]>([])
const mode=ref('file')
const data=computed(()=>mode.value==='file'?files.value[0]?.file:raw.value.trim())
const torrent=computed(()=>data.value instanceof File && /\.torrent$/i.test(data.value.name))
const direct=ref(false)
const acceptedDirect=ref(false)
const canIndex=computed(()=>!props.basic&&!torrent.value&&(mode.value==='text'||!!data.value))
watch([scope,mode],()=>direct.value=false)
const unavailable=computed(()=>props.basic&&!torrent.value&&props.status && !(scope.value==='i2p'?props.status.i2p_enabled:props.status.crawler_enabled))

async function send(){
  if(busy.value||!data.value||unavailable.value)return
  const type=torrent.value?'application/x-bittorrent':'application/x-ndjson'
  busy.value=true
  receipt.value=undefined
  try{
    acceptedDirect.value=canIndex.value&&direct.value
    const result=await props.api<Receipt>('/api/import?scope='+scope.value+(acceptedDirect.value?'&index=true':''),{method:'POST',headers:{'Content-Type':type},body:data.value})
    receipt.value=result
    if(result.accepted)emit('imported',scope.value)
    if(result.accepted&&!result.rejected&&!result.error){
      raw.value=''
      files.value=[]
      direct.value=false
    }
  }catch(e){receipt.value={error:message(e)}}
  finally{busy.value=false}
}
</script>
<template>
  <AModal visible title="导入种子" title-align="start" width="min(94vw,590px)" :mask-closable="!busy" :closable="!busy"
    :esc-to-close="!busy" :cancel-button-props="{disabled:busy}" :cancel-text="receipt?.accepted?'完成':'取消'" :ok-button-props="{disabled:!data||unavailable}"
    :ok-loading="busy" ok-text="开始导入" @cancel="emit('close')" @ok="send">
    <div class="upload">
      <div class="between">
        <AButtonGroup>
          <AButton :disabled="busy" :type="mode==='file'?'primary':'secondary'" @click="mode='file';receipt=undefined">上传文件</AButton>
          <AButton :disabled="busy" :type="mode==='text'?'primary':'secondary'" @click="mode='text';receipt=undefined">粘贴链接</AButton>
        </AButtonGroup>
        <ASelect v-model="scope" :disabled="busy" aria-label="导入网络" class="scope" @change="receipt=undefined">
          <AOption v-for="(name,key) in scopes" :key="key" :value="key">{{name}}</AOption>
        </ASelect>
      </div>
      <AUpload v-if="mode==='file'" v-model:file-list="files" :disabled="busy" :auto-upload="false" :limit="1" draggable
        accept=".torrent,.jsonl,.ndjson,.json,.txt" tip="支持 .torrent 文件或逐行 JSON、磁力链接列表" @change="receipt=undefined;direct=false"/>
      <ATextarea v-else v-model="raw" :disabled="busy" :textarea-attrs="{'aria-label':'磁力链接'}" placeholder="粘贴磁力链接或 bitmagnet JSON，每行一条"
        :auto-size="{minRows:6,maxRows:9}" @input="receipt=undefined"/>
      <ACheckbox v-if="canIndex" v-model="direct" :disabled="busy" @change="receipt=undefined">直接收录完整 JSON 记录（未经种子校验）</ACheckbox>
      <AAlert v-if="canIndex&&direct" type="warning">只导入可信来源的记录。含名称、大小和哈希的完整 JSON 可直接收录，并标为「未校验」。</AAlert>
      <p v-else-if="!receipt" class="muted">{{basic?'基本模式不接受私有种子。磁力链接与 JSON 仅保存在内存中等待校验，重启后可能丢失。':'仅导入元数据。磁力链接和 JSON 需抓取并校验后才会出现在索引中。'}}</p>
      <AAlert v-if="unavailable && !receipt" type="warning">目标网络未开启采集，请选择非私有 .torrent 文件。</AAlert>
      <AAlert v-if="receipt" :type="receipt.error||receipt.rejected?'warning':'success'" role="status">
        <strong v-if="receipt.accepted!=null">已接收 {{receipt.accepted}} 项，拒绝 {{receipt.rejected || 0}} 项</strong>
        <p v-if="receipt.error">{{receipt.error}} <span v-if="receipt.resume_line">（第 {{receipt.resume_line}} 行）</span></p>
        <p v-for="err in receipt.errors" :key="err.line">第 {{err.line}} 行 · {{err.error}}</p>
        <p v-if="receipt.accepted">{{acceptedDirect?'直接收录的记录将在批量写入后显示。':'完成校验和批量写入后，可刷新索引查看。'}}</p>
      </AAlert>
    </div>
  </AModal>
</template>
