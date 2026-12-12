import { type Facets, type Scope } from './catalog'

export interface ReprocessOptions {
  classifier_workflow:string
  classifier_rematch:boolean
  apis_disabled:boolean
  local_search_disabled:boolean
}
export function processing():ReprocessOptions{
  return {classifier_workflow:'',classifier_rematch:false,apis_disabled:false,local_search_disabled:false}
}
export interface BatchOptions extends ReprocessOptions {
  scope:Scope
  purge:boolean
  batch_size:number
  chunk_size:number
  content_types:string[]
  orphans:boolean
}
export const statuses={
  pending:{label:'等待中',color:'arcoblue'},
  retry:{label:'等待重试',color:'orange'},
  processed:{label:'已处理',color:'green'},
  failed:{label:'处理失败',color:'red'},
}
export type JobStatus=keyof typeof statuses
export const jobStates=Object.keys(statuses) as JobStatus[]
export const defaultQueue='process_torrent_batch'
export function queueLabel(name:string){
  return name===defaultQueue?'批量处理种子':name
}
export interface Job {
  id:string
  queue:string
  status:JobStatus
  payload:string
  priority:number
  retries:number
  max_retries:number
  run_after:string
  ran_at?:string
  created_at:string
  error?:string
  processed:number
  running:boolean
}
export interface JobPage {
  items:Job[]|null
  total:number
  has_more:boolean
  facets?:Facets
}
export interface JobFilter {
  queues:string[]
  statuses:JobStatus[]
}
export function filterParams(filter:JobFilter){
  const params=new URLSearchParams()
  if(filter.queues.length)params.set('queues',filter.queues.join(','))
  if(filter.statuses.length)params.set('statuses',filter.statuses.join(','))
  return params
}
export function pretty(json:string){
  try{return JSON.stringify(JSON.parse(json),null,2)}
  catch{return json}
}
