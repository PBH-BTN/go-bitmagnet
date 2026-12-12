<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { init, use, type EChartsType } from 'echarts/core'
import { BarChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent, DataZoomComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { steps, type Timeline } from './metrics'

use([BarChart,GridComponent,TooltipComponent,LegendComponent,DataZoomComponent,CanvasRenderer])
const props=defineProps<{timeline:Timeline}>()
const host=ref<HTMLDivElement>()
let chart:EChartsType|undefined
let observer:ResizeObserver|undefined
function draw(){
  if(!chart)return
  const {times,lines,step}=props.timeline
  const dates=times.map(ms=>new Date(ms).toISOString().slice(0,step==='day'?10:16).replace('T',' '))
  const zoom=times.length>60
  chart.setOption({
    animation:false,
    grid:{top:50,bottom:zoom?75:35,left:50,right:22,outerBoundsMode:'same'},
    tooltip:{trigger:'axis',renderMode:'richText',confine:true,axisPointer:{type:'shadow'}},
    legend:{top:2,itemWidth:12,itemHeight:10,itemGap:18,textStyle:{color:'#4e5969'}},
    xAxis:{
      type:'category',data:dates,axisTick:{show:false},axisLine:{lineStyle:{color:'#e5e6eb'}},
      axisLabel:{color:'#86909c',hideOverlap:true,formatter:(s:string)=>step==='day'?s.slice(5):times.length*steps[step]<=86400000?s.slice(11):s.slice(5)},
    },
    yAxis:{
      type:'value',minInterval:1,splitNumber:4,splitLine:{lineStyle:{color:'#edf0f5',type:'dashed'}},
      axisLabel:{color:'#86909c',formatter:(n:number)=>n>=10000?Number((n/1e4).toFixed(1))+'万':String(n)},
    },
    dataZoom:zoom?[{type:'slider',bottom:8,height:22,showDetail:false,brushSelect:false}]:[],
    series:lines.map(line=>({
      name:line.name,type:'bar',stack:'total',barMaxWidth:32,itemStyle:{color:line.color},
      data:line.values,emphasis:{focus:'series'},
    })),
  },{notMerge:true})
}
onMounted(()=>{
  if(!host.value)return
  chart=init(host.value)
  draw()
  observer=new ResizeObserver(()=>chart?.resize())
  observer.observe(host.value)
})
watch(()=>props.timeline,draw)
onUnmounted(()=>{
  observer?.disconnect()
  chart?.dispose()
  chart=undefined
})
</script>
<template>
  <div class="history-chart" ref="host" role="img" aria-label="按时间段统计的记录数，横轴为 UTC 时间"/>
</template>
