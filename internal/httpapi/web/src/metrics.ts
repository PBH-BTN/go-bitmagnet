import { label } from './filters'
import { queueLabel, type JobStatus } from './jobs'

export interface TorrentBucket {
  source:string
  bucket:string
  updated:boolean
  count:number
}
export interface QueueBucket {
  queue:string
  status:JobStatus
  created_at_bucket:string
  ran_at_bucket?:string
  count:number
  latency?:number
}
export type Bucket=TorrentBucket|QueueBucket
export const steps={minute:60_000,hour:3_600_000,day:86_400_000}
export type Step=keyof typeof steps
export const presetRanges=[
  {name:'近 1 小时',hours:1,step:'minute'},
  {name:'近 24 小时',hours:24,step:'hour'},
  {name:'近 7 天',hours:168,step:'hour'},
  {name:'近 30 天',hours:720,step:'day'},
  {name:'近 90 天',hours:2160,step:'day'},
] as const

export type Range={start:number;end:number;step:Step}
export interface Timeline {
  times:number[]
  step:Step
  lines:{name:string;color:string;values:number[]}[]
}
export type EventType='all'|'added'|'updated'
export const events={all:'全部记录',added:'首次收录',updated:'再次发现'}

export function duration(ns:number){
  if(ns<1e6)return (ns/1e6).toFixed(2)+' 毫秒'
  if(ns<1e9)return Math.round(ns/1e6).toLocaleString()+' 毫秒'
  if(ns<60e9)return (ns/1e9).toFixed(1)+' 秒'
  if(ns<3600e9)return (ns/60e9).toFixed(1)+' 分钟'
  return (ns/3600e9).toFixed(1)+' 小时'
}

// The API groups timestamps in UTC. Keep a contiguous axis even across empty
// hours and DST boundaries. Each queue item contributes to one status only.
export function summarize(data:Bucket[],range:Range,queue:boolean,event:EventType){
  const delta=steps[range.step]
  const begin=Math.floor(range.start/delta)*delta
  const length=Math.floor((range.end-begin)/delta)+1
  const times=Array.from({length},(_,i)=>begin+delta*i)
  const series={
    added:{name:events.added,color:'#165dff',values:new Array<number>(length).fill(0)},
    updated:{name:events.updated,color:'#14c9c9',values:new Array<number>(length).fill(0)},
    pending:{name:'等待中',color:'#165dff',values:new Array<number>(length).fill(0)},
    retry:{name:'等待重试',color:'#ff9a2e',values:new Array<number>(length).fill(0)},
    processed:{name:'已处理',color:'#00b42a',values:new Array<number>(length).fill(0)},
    failed:{name:'处理失败',color:'#f53f3f',values:new Array<number>(length).fill(0)},
  }
  const group=new Map<string,number>()
  let total=0,updated=0,processed=0,failed=0,wait=0,timed=0
  for(const b of data){
    const job='queue' in b
    const key=job?b.status:b.updated?'updated':'added'
    if(!job&&event!=='all'&&key!==event)continue
    const ms=Date.parse(job?b.ran_at_bucket||b.created_at_bucket:b.bucket)
    const i=Math.floor((ms-begin)/delta)
    if(!Number.isInteger(i)||i<0||i>=length||!Object.hasOwn(series,key))continue
    series[key].values[i]+=b.count
    total+=b.count
    if(job){
      if(b.status==='processed')processed+=b.count
      if(b.status==='failed')failed+=b.count
      if(b.latency!=null){timed+=b.count;wait+=b.latency}
    }else if(b.updated)updated+=b.count
    const name=job?b.queue:b.source
    group.set(name,(group.get(name)||0)+b.count)
  }
  const lines=queue?[series.processed,series.pending,series.retry,series.failed]:
    event==='all'?[series.added,series.updated]:[series[event]]
  const timeline:Timeline={times,lines,step:range.step}
  const groups=Array.from(group,([value,count])=>({
    value,count,label:queue?queueLabel(value):label('source',value),
  })).sort((a,b)=>b.count-a.count)
  const stats=queue?[
    ['任务总数',total],['已处理',processed],['处理失败',failed],['平均调度延迟',timed?duration(wait/timed):'—'],
  ]:[
    ['收录记录',total],['首次收录',total-updated],['再次发现',updated],['收录来源',groups.length],
  ]
  return {timeline,groups,stats,total}
}
