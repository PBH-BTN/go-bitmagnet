import {strict as assert} from 'node:assert'

const queue='process_torrent_batch'
const job={
  id:'job01',queue,status:'pending',payload:'{"scope":"public","batch_size":100}',
  priority:10,retries:0,max_retries:2,processed:0,
  created_at:'2025-04-01T15:47:00Z',run_after:'2025-04-01T15:47:00Z',
}

export async function operations(page,base,capture,changes,ids){
  const button=name=>page.getByRole('button',{name,exact:true})
  const text=name=>page.getByText(name,{exact:true})
  const grid=page.locator('.queue .arco-list')
  let params,metrics,batch,purge
  await page.route(base.origin+'/api/jobs**',async route=>{
    const req=route.request()
    const url=new URL(req.url())
    if(url.pathname.endsWith('/reprocess')){
      batch=req.postDataJSON()
      return route.fulfill({status:202,json:job})
    }
    if(url.pathname.endsWith('/purge')){
      purge=req.postDataJSON()
      return route.fulfill({json:{purged:1}})
    }
    params=url.searchParams
    const rows=Array.from({length:26},(_,i)=>({
      ...job,id:'job'+String(i+1).padStart(2,'0'),running:i===1,status:i===2?'failed':i>2?'processed':'pending',
      processed:i>2?i:0,error:i===2?'工作流不匹配':'',
    })).filter(j=>!params.has('statuses')||params.get('statuses').split(',').includes(j.status))
    const offset=Number(params.get('offset'))
    const facets={queue:[{value:queue,count:rows.length}],status:['pending','processed','failed'].map(value=>({
      value,count:rows.filter(j=>j.status===value).length,
    }))}
    return route.fulfill({json:{items:rows.slice(offset,offset+Number(params.get('limit'))),total:rows.length,facets}})
  })
  await page.route(base.origin+'/api/metrics/*',async route=>{
    const url=new URL(route.request().url())
    metrics=url.searchParams
    const start=Date.parse(metrics.get('start_time'))
    const end=Date.parse(metrics.get('end_time'))
    assert.ok(Number.isFinite(start)&&Number.isFinite(end)&&start<end)
    const time=i=>new Date(Math.floor(end/3600000-i)*3600000).toISOString()
    const buckets=url.pathname.endsWith('/torrents')?
      Array.from({length:21},(_,i)=>({bucket:time(i),source:i%2?'dht':'import',updated:i%3===0,count:i+1})):
      [{queue,status:'processed',created_at_bucket:time(3),ran_at_bucket:time(2),count:2,latency:5000000000},
       {queue,status:'pending',created_at_bucket:time(1),count:1}]
    return route.fulfill({json:{buckets}})
  })
  await page.locator('.head-row .arco-checkbox').click()
  await button('重新分类').click()
  await page.getByText(/如果工作流包含 delete/).waitFor()
  await text('强制重新匹配').click()
  await button('确定').click()
  await page.locator('.manage').waitFor({state:'detached'})
  assert.equal(changes.at(-1).reprocess.classifier_rematch,true)
  const before=changes.length
  await page.locator('.head-row .arco-checkbox').click()
  await button('物理删除').click()
  await button('继续确认').click()
  await page.getByPlaceholder('输入确认文字').fill('删除 1 项')
  assert.ok(await button('永久删除').isDisabled())
  await page.locator('.arco-modal').getByRole('button',{name:'取消',exact:true}).click()
  assert.equal(changes.length,before)
  await button('物理删除').click()
  await button('继续确认').click()
  await capture('delete')
  await page.getByPlaceholder('输入确认文字').fill('删除 2 项')
  await button('永久删除').click()
  await text('已删除 2 项').waitFor()
  assert.deepEqual(changes.at(-1),{scope:'public',ids,action:'delete'})

  await button('历史统计').click()
  await page.locator('.history-chart canvas').first().waitFor()
  await text('231').waitFor()
  assert.equal(metrics.get('bucket_duration'),'hour')
  assert.equal(metrics.get('scope'),'public')
  await capture('history')
  await text('数据').click()
  await page.locator('.metrics-table tbody tr').first().waitFor()
  const change=page.waitForRequest(req=>req.url().includes('/metrics/torrents?')&&req.url().includes('scope=i2p'))
  await text('I2P').click()
  await change
  await button('任务队列').click()
  await grid.getByText('job01').waitFor()
  await capture('jobs')
  await button('查看任务 job01').click()
  await page.locator('.job-detail pre').getByText(/batch_size/).waitFor()
  await page.keyboard.press('Escape')
  await page.locator('.queue .arco-pagination-item').filter({hasText:/^2$/}).click()
  await grid.getByText('job26').waitFor()
  assert.equal(params.get('offset'),'25')
  await button('筛选处理失败').click()
  await grid.getByText('job03').waitFor()
  assert.equal(params.get('statuses'),'failed')
  assert.equal(params.get('offset'),'0')
  await button('清理队列').click()
  await button('核对清理范围').click()
  assert.ok(await button('确认清理').isDisabled())
  assert.equal(purge,undefined)
  await text('我已核对范围，确认清理').click()
  await button('确认清理').click()
  await text('已清理 1 条队列记录').waitFor()
  assert.deepEqual(purge,{queues:[],statuses:['failed']})
  await button('批量重新处理').click()
  await text('强制重新匹配').click()
  await text('只处理缺少内容分类的种子').click()
  await capture('reprocess')
  await button('提交任务').click()
  await text('任务已入队 · job01').waitFor()
  assert.equal(batch.orphans,true)
  assert.equal(batch.classifier_rematch,true)
  assert.equal(batch.batch_size,100)
  assert.equal(batch.chunk_size,10000)
  assert.equal(batch.purge,false)
  await page.setViewportSize({width:375,height:812})
  await capture('jobs-mobile')
  await text('队列统计').click()
  await page.locator('.history-chart canvas').first().waitFor()
  await text('2.5 秒').waitFor()
  await capture('job-metrics-mobile')
  await page.setViewportSize({width:1440,height:900})
}
