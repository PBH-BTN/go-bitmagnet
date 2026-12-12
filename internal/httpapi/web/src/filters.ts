import { IconCalendar, IconVideoCamera, IconCode, IconLanguage, IconLayers, IconDesktop, IconCloud, IconTags, IconFileVideo, IconApps } from '@arco-design/web-vue/es/icon'
import { categories, displayHash, types, type Category, type ContentType, type Scope, type Torrent } from './catalog'

export const groups = {
  content_type: { label:'内容类型', icon:IconVideoCamera },
  tag: { label:'标签', icon:IconTags },
  source: { label:'收录来源', icon:IconCloud },
  resolution: { label:'分辨率', icon:IconDesktop },
  year: { label:'年份', icon:IconCalendar },
  language: { label:'语言', icon:IconLanguage },
  genre: { label:'题材', icon:IconLayers },
  codec: { label:'编码', icon:IconCode },
  video_source: { label:'片源', icon:IconFileVideo },
  category: { label:'文件分类', icon:IconApps },
}
export const exact = {
  min_size: '最小字节数', max_size: '最大字节数', min_seeders: '最少做种数', season: '季',
  episode: '集', imdb_id: 'IMDb ID', tmdb_id: 'TMDB ID',
}
export const order = {
  latest:'最近发现', oldest:'最早发现', size_desc:'从大到小', size_asc:'从小到大',
  seeders:'做种数', leechers:'下载数', files_desc:'文件数', name:'名称排序'
}
export const visibility = { visible:'正常', hidden:'已隐藏', blocked:'已屏蔽', all:'全部状态' }
export const sizeOptions = [
  ['不限大小','',''],['小于 100 MiB','','104857599'],['100 MiB 至 1 GiB','104857600','1073741823'],
  ['1 至 10 GiB','1073741824','10737418239'],['10 GiB 及以上','10737418240',''],
]

export type Group = keyof typeof groups
type Exact = keyof typeof exact
export type Fields = Record<Group | Exact, string> & {
  q: string; scope: Scope; sort: keyof typeof order; visibility: keyof typeof visibility; files: string; tag_all:string
}
export const groupKeys = Object.keys(groups) as Group[]
export const exactKeys = Object.keys(exact) as Exact[]
export const list = (values?:string) => values ? values.split(',').map(s=>s.trim()).filter(Boolean) : []
export function defaults(scope:Scope='public'):Fields {
  const base = Object.fromEntries([...groupKeys,...exactKeys].map(k=>[k,''])) as Record<Group|Exact,string>
  return {...base, scope, q:'', sort:'latest', visibility:'visible', files:'', tag_all:''}
}

export function fromHash(params:URLSearchParams) {
  const fields=defaults(params.get('scope')==='i2p'?'i2p':'public')
  const sort=params.get('sort') as Fields['sort']
  const state=params.get('visibility') as Fields['visibility']
  if (Object.hasOwn(order,sort)) fields.sort=sort
  if (Object.hasOwn(visibility,state)) fields.visibility=state
  fields.q=params.get('q')||''
  fields.files=params.get('files')==='true'?'true':''
  fields.tag_all=params.get('tag_all')==='true'?'true':''
  for(const key of [...groupKeys,...exactKeys]) fields[key]=params.get(key)||''
  return fields
}
export function toParams(fields:Fields){
  return new URLSearchParams(Object.entries(fields).filter(([k,v])=>!!v && !(k==='visibility' && v==='visible')))
}
export function toggle(fields:Fields,key:Group,value:string){
  const values=new Set(list(fields[key]))
  if (values.has(value)) values.delete(value)
  else if (key==='year') return {...fields,[key]:value}
  else values.add(value)
  return {...fields,[key]:[...values].join(',')}
}
export function label(key:string,value:string) {
  if (key==='category') return categories[value as Category]?.label || value
  if (key==='content_type') return types[value as ContentType]?.label || value
  if (key==='source') {
    const names:Record<string,string>={dht:'DHT',import:'导入',i2p:'I2P'}
    return Object.hasOwn(names,value)?names[value]:value
  }
  if (key==='language' && /^[a-z]{2,3}(-[a-z]{2})?$/i.test(value)) {
    try { return languageNames.of(value)||value } catch { return value }
  }
  return value
}
const languageNames=new Intl.DisplayNames('zh-CN',{type:'language',fallback:'none'})

export function description(t:Torrent) {
  const part=(prefix:string,num?:number)=>num?prefix+String(num).padStart(2,'0'):''
  return [t.year,part('S',t.season)+part('E',t.episode),t.resolution,t.video_source,t.codec,
    t.languages?.map(l=>label('language',l)).join(' / ')].filter(Boolean).join(' · ')
}
export function secondary(t:Torrent) {
  const normalize=(s:string)=>s.normalize('NFKC').toLowerCase().replace(/[^\p{L}\p{N}]/gu,'')
  const title=normalize(t.title||'')
  const repeated=!title || title===normalize(t.name) || title===normalize(t.name.replace(/\.[a-z0-9]{1,8}$/i,''))
  return [repeated?'':t.title,description(t)].filter(Boolean).join(' · ')||displayHash(t)
}
export function content(t:Torrent) {
  return (t.content_type && t.content_type!=='other' && types[t.content_type]) || categories[t.category] || categories.other
}
export function download(blob:Blob,name:string) {
  const link=document.createElement('a')
  const objectURL=URL.createObjectURL(blob)
  link.href=objectURL
  link.download=name+'.ndjson'
  link.click()
  window.setTimeout(()=>URL.revokeObjectURL(objectURL),60000)
}
