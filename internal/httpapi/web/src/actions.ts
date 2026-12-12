import { IconDelete, IconStop, IconEyeInvisible, IconEdit, IconRefresh, IconTags, IconUndo } from '@arco-design/web-vue/es/icon'
import { type Torrent } from './catalog'

export const actions = {
  tags:{ name:'编辑标签', icon:IconTags, text:'' },
  classify:{ name:'修正分类', icon:IconEdit, text:'调整文件分类或内容类型。未指定的字段保持原值。' },
  reclassify:{ name:'重新分类', icon:IconRefresh, text:'根据名称与已保存的目录重新识别，覆盖人工分类和影片匹配，保留标签。' },
  hide:{ name:'隐藏', icon:IconEyeInvisible, text:'从正常列表中隐藏。后续采集仍会继续，可在“已隐藏”中恢复。' },
  block:{ name:'屏蔽', icon:IconStop, text:'从正常列表中移除，同时停止再次采集和导入。可在“已屏蔽”中恢复。' },
  restore:{ name:'恢复', icon:IconUndo, text:'解除隐藏和屏蔽，恢复至正常列表。' },
  delete:{ name:'物理删除', icon:IconDelete, text:'删除选中的索引记录及关联数据，此操作不可撤销。若只需从索引中移除显示，可改用隐藏或屏蔽。' },
}
export type Action = keyof typeof actions
export type Operation = { rows:Torrent[]; action:Action }
export function permitted(key:Action, rows:Torrent[]){
  if(key==='delete')return rows.length>0
  if(key==='restore')return rows.some(t=>t.hidden || t.blocked)
  if(key==='hide')return rows.every(t=>!t.hidden && !t.blocked)
  if(key==='block')return rows.some(t=>!t.blocked)
  return rows.every(t=>!t.hidden && !t.blocked)
}
export function effectiveRows(key:Action, rows:Torrent[]){
  return rows.filter(t=>permitted(key,[t]))
}
