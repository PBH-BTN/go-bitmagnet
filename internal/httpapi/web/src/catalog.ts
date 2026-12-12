import { BookOpen, Boxes, FileAudio2, FileImage, Film, Package, PanelsTopLeft } from 'lucide-vue-next'

export const categories = {
  '': { label: '全部', icon: Boxes },
  video: { label: '视频', icon: Film },
  audio: { label: '音频', icon: FileAudio2 },
  book: { label: '电子书', icon: BookOpen },
  software: { label: '软件', icon: PanelsTopLeft },
  image: { label: '图片', icon: FileImage },
  other: { label: '其他', icon: Package },
}
export type Category = keyof typeof categories
export type Scope = 'public' | 'i2p'
export const scopes: Record<Scope,string> = { public: '公网', i2p: 'I2P' }
export interface Torrent {
  name: string
  id: string
  v1: string
  v2: string
  category: Category
  total_size: number
  file_count: number
  files: {path: string; size: number}[] | null
  scope: Scope
  private: boolean
  first_seen: string
  last_seen: string
  source: string
  seeders?: number
  leechers?: number
}
export interface Page { items: Torrent[]; has_more: boolean }
export interface Status {
  started_at: string; database_ok: boolean; crawler_enabled: boolean; i2p_enabled: boolean
  discovered: number; cache_hits: number; known: number; pending: number
  failed: number; imported: number; written: number; batches: number; retries: number
  wal_bytes: number; buffered: number; last_write: string; routes: Record<string,string>
}
export interface Receipt {
  accepted?: number
  rejected?: number
  errors?: {line:number; error:string}[]
  error?: string
  resume_line?: number
}
export type RequestAPI = <T>(url: string, init?: RequestInit) => Promise<T>

export function formatBytes(n: number) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
  if (n < 1024) return n + ' B'
  const i = Math.min(units.length - 1, Math.floor(Math.log(n) / Math.log(1024)))
  return Number((n / 1024 ** i).toFixed(2)) + ' ' + units[i]
}

const date = new Intl.DateTimeFormat('zh-CN', {year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hourCycle:'h23'})
export function when(raw: string) {
  return raw && Date.parse(raw) > 0 ? date.format(new Date(raw)) : '—'
}

export function magnet(t: Torrent) {
  if (t.private || t.scope !== 'public') return ''
  const xt = []
  if (/^[a-f\d]{40}$/i.test(t.v1)) xt.push('xt=urn:btih:' + t.v1)
  if (/^[a-f\d]{64}$/i.test(t.v2)) xt.push('xt=urn:btmh:1220' + t.v2)
  return xt.length ? 'magnet:?' + xt.join('&') + '&dn=' + encodeURIComponent(t.name) : ''
}

export function displayHash(t: Torrent) {
  const id = t.v1 || t.v2 || t.id
  return id.slice(0,8) + '…' + id.slice(-6)
}

export function message(error: unknown) {
  return error instanceof Error ? error.message : '请求失败，请稍后重试'
}
