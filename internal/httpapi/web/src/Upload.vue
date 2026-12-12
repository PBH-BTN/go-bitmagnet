<script setup lang="ts">
import { ref } from 'vue'
import { CheckCircle2, CloudUpload, FileText, TriangleAlert } from 'lucide-vue-next'
import Modal from './Modal.vue'
import { scopes, formatBytes, message, type Receipt, type RequestAPI, type Scope } from './catalog'

const props = defineProps<{ api: RequestAPI; initial: Scope }>()
const emit = defineEmits<{ close: []; imported: [scope: Scope] }>()
const scope = ref(props.initial)
const raw = ref('')
const busy = ref(false)
const receipt = ref<Receipt>()
const file = ref<File>()
const drop = ref(false)
const mode = ref('file')
const picker = ref<HTMLInputElement>()

function select(f?: File) {
  drop.value = false
  receipt.value = undefined
  file.value = f
  if (picker.value) picker.value.value = ''
}
async function send() {
  if (busy.value) return
  const data = mode.value==='file' ? file.value : raw.value.trim()
  if (!data) return
  const torrent = typeof data!=='string' && /\.torrent$/i.test(data.name)
  const type = torrent ? 'application/x-bittorrent' : 'application/x-ndjson'
  busy.value = true
  receipt.value = undefined
  try {
    const result = await props.api<Receipt>('/api/import?scope='+scope.value,{method:'POST',headers:{'Content-Type':type},body:data})
    receipt.value = result
    if (result.accepted) emit('imported',scope.value)
    if (result.accepted && !result.rejected && !result.error) {
      raw.value = ''
      file.value = undefined
    }
  } catch (e) {
    receipt.value = {error: message(e)}
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="导入种子" :busy="busy" @close="emit('close')">
    <form @submit.prevent="send">
      <fieldset :disabled="busy">
        <div class="between upload-tools">
          <div class="switch">
            <button type="button" :class="{active:mode==='file'}" @click="mode='file'; receipt=undefined">上传文件</button>
            <button type="button" :class="{active:mode==='text'}" @click="mode='text'; receipt=undefined">粘贴链接</button>
          </div>
          <select v-model="scope" aria-label="导入网络" @change="receipt=undefined">
            <option v-for="(name,value) in scopes" :key="value" :value="value">{{ name }}</option>
          </select>
        </div>
        <template v-if="mode==='file'">
          <input ref="picker" hidden type="file" accept=".torrent,.jsonl,.ndjson,.json,.txt" @change="select(picker?.files?.[0])" />
          <button type="button" class="upload-area" :class="{dragging:drop}" @click="picker?.click()"
            @dragover.prevent="drop=true" @dragleave="drop=false" @drop.prevent="select($event.dataTransfer?.files[0])">
            <template v-if="file"><FileText /><strong>{{ file.name }}</strong>{{ formatBytes(file.size) }} · 点击更换文件</template>
            <template v-else><CloudUpload /><strong>拖放文件到这里，或点击选择</strong>.torrent 文件或逐行 JSON、磁力链接列表</template>
          </button>
        </template>
        <textarea v-else v-model="raw" aria-label="磁力链接" placeholder="粘贴磁力链接或 bitmagnet JSON，每行一条" @input="receipt=undefined"></textarea>
        <p class="muted">仅导入元数据。链接和 JSON 需要抓取并校验后才会出现在索引中。</p>
        <div v-if="receipt" class="feedback" :class="{warning:receipt.error || receipt.rejected}" role="status">
          <component :is="receipt.error || receipt.rejected ? TriangleAlert : CheckCircle2" />
          <div>
            <strong v-if="receipt.accepted!=null">已接收 {{ receipt.accepted }} 项，拒绝 {{ receipt.rejected || 0 }} 项</strong>
            <p v-if="receipt.error">{{ receipt.error }} <span v-if="receipt.resume_line">（第 {{ receipt.resume_line }} 行）</span></p>
            <p v-for="err in receipt.errors" :key="err.line">第 {{ err.line }} 行 · {{ err.error }}</p>
            <p v-if="receipt.accepted">完成校验和批量写入后，可刷新索引查看。</p>
          </div>
        </div>
        <div class="actions">
          <button type="button" class="outline" @click="emit('close')">{{receipt?.accepted ? '完成' : '取消'}}</button>
          <button class="primary" :disabled="mode==='file' ? !file : !raw.trim()">{{busy?'正在提交…':'开始导入'}}</button>
        </div>
      </fieldset>
    </form>
  </Modal>
</template>
