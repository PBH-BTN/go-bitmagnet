import { strict as assert } from 'node:assert'
import { operations } from './jobs.mjs'

// The Go fixture covers live HTTP/token/import. Supply richer API responses only
// in this browser context to exercise management, password sessions and basic mode.
export async function features(page,base,capture) {
  const button=name=>page.getByRole('button',{name,exact:true})
  const template={
    id:'b'.repeat(64),scope:'public',v1:'1'.repeat(40),name:'Sintel.2010.1080p.WEB-DL.H.264.mkv',total_size:799900999,
    category:'video',title:'Sintel',year:2010,content_type:'movie',overview:'Blender Foundation 开源动画',
    release_group:'Blender',file_count:1,resolution:'1080p',codec:'H.264',languages:['en'],genres:null,seeders:13,leechers:2,
    tags:['开源'],source:'import',first_seen:'2024-06-01T12:00:00Z',last_seen:'2024-06-01T12:00:00Z',
    files:[{path:'Sintel.mkv',size:799900999}],
  }
  const rows=[template,{...template,id:'a'.repeat(64),v1:'2'.repeat(40),name:'Big Buck Bunny (2008).mkv',title:'Big Buck Bunny',year:2008,
    tags:null,source:'dht',resolution:'720p',languages:null,private:true}]
  const group=values=>values.map(value=>({value,count:1}))
  const facets={content_type:[{value:'movie',count:2}],source:group(['dht','import']),tag:group(['开源']),
    language:group(['en']),resolution:group(['1080p','720p']),year:group(['2010','2008']),category:[{value:'video',count:2}]}
  const changes=[]
  let role='',mode='full',params,loggedOut=false
  await page.route(base.origin+'/api/**',async route=>{
    const req=route.request()
    const url=new URL(req.url())
    const json=data=>route.fulfill({json:data})
    if(url.pathname==='/api/session'){
      if(req.method()==='POST'){
        const user=req.postDataJSON()
        assert.equal(user.password,'test-password')
        role=user.username
      } else if(req.method()==='DELETE'){loggedOut=true;role=''}
      return json({authenticated:!!role,role,mode,token_enabled:true,password_enabled:true})
    }
    if(url.pathname==='/api/status'){
      return json({database_ok:true,mode,processor_enabled:true,started_at:template.first_seen,written:0,retries:0,known:0,cache_hits:0,failed:0,buffered:0,
        pending:0,wal_bytes:0,discovered:1,imported:1,batches:0,crawler_enabled:false,i2p_enabled:false,routes:{}})
    }
    if(url.pathname==='/api/search'){
      params=url.searchParams
      const {v1,name,total_size,scope}=template
      if(mode==='basic')return json({items:[{v1,id:v1,name,total_size,scope}],total:1})
      return json({items:rows,total:2,facets})
    }
    if(url.pathname.startsWith('/api/torrents/')){
      const {v1,name,total_size,scope}=template
      return json(mode==='basic'?{v1,id:v1,name,total_size,scope}:template)
    }
    if(url.pathname==='/api/manage'){
      const body=req.postDataJSON()
      changes.push(body)
      return json({updated:body.ids.length})
    }
    if(url.pathname==='/api/export')return route.fulfill({contentType:'application/x-ndjson',body:'{"name":"Sintel"}\n'})
    return route.abort()
  })
  const login=async(username)=>{
    await page.getByPlaceholder('用户名').fill(username)
    await page.getByPlaceholder('密码',{exact:true}).fill('test-password')
    await button('登录').click()
    await page.locator('.item').first().waitFor()
  }
  await page.goto(base.href)
  await capture('login')
  await login('admin')
  assert.equal(params.get('facets'),'true')
  await capture('full')
  assert.equal(await button('复制磁力链接').count(),1)
  await page.locator('.facets').getByText('电影',{exact:true}).click()
  await page.waitForURL(/content_type=movie/)
  await button('高级检索').click()
  await page.getByPlaceholder('如 2024').fill('2010')
  await page.getByText('同时检索文件路径').click()
  await capture('advanced')
  await button('应用筛选').click()
  await page.waitForURL(/year=2010/)
  assert.match(page.url(),/files=true/)
  await page.locator('.head-row .arco-checkbox').click()
  await button('编辑标签').click()
  await page.getByPlaceholder('输入标签，用逗号分隔').fill('电影,收藏')
  await button('确定').click()
  await page.getByText('已更新 2 项').waitFor()
  assert.deepEqual(changes,[{action:'add_tags',tags:['电影','收藏'],scope:'public',ids:rows.map(r=>r.id)}])
  await page.locator('.item').first().click()
  await page.getByText(template.overview).waitFor()
  await capture('media')
  await button('修正分类').click()
  await page.locator('.manage .arco-select-view').last().click()
  await page.locator('.arco-select-option').getByText('剧集',{exact:true}).click()
  await button('确定').click()
  await page.getByText('已更新 1 项').waitFor()
  assert.equal(changes.at(-1).content_type,'tv_show')
  await page.getByText(template.overview).waitFor()
  await page.locator('.arco-modal-close-btn').click()
  await button('导出').click()
  const pending=page.waitForEvent('download')
  await page.locator('.arco-popconfirm').getByRole('button',{name:'导出'}).click()
  const download=await pending
  assert.match(download.suggestedFilename(),/\.ndjson$/)
  await button('运行状态').click()
  await page.locator('.stat-row').first().waitFor()
  assert.equal(await page.locator('.breakdown section').count(),4)
  await capture('stats')
  facets.language=[]
  await button('刷新').click()
  await page.locator('.breakdown h3').getByText('标签').waitFor()
  assert.equal(await page.locator('.breakdown section').count(),4)
  await page.locator('.stat-row').getByText('1080p').click()
  await page.waitForURL(/resolution=1080p/)
  await operations(page,base,capture,changes,rows.map(t=>t.id))
  await button('退出登录').click()
  await login('reader')
  assert.ok(loggedOut)
  assert.equal(await button('导入种子').count(),0)
  assert.equal(await button('任务队列').count(),0)
  assert.equal(await button('历史统计').count(),1)
  assert.equal(await page.locator('.head-row .arco-checkbox').count(),0)
  await button('退出登录').click()
  mode='basic'
  await login('admin')
  await page.getByText('基本模式',{exact:true}).waitFor()
  assert.equal(params.get('sort'),'name')
  assert.equal(await button('高级检索').count(),0)
  assert.equal(await button('任务队列').count(),0)
  assert.equal(await button('历史统计').count(),0)
  assert.equal(await page.locator('.facets').count(),0)
  assert.equal(await page.locator('.head-row .arco-checkbox').count(),0)
  await capture('basic')
  await page.locator('.item').click()
  await page.getByText(template.v1,{exact:true}).waitFor()
  assert.equal(await button('编辑标签').count(),0)
  await page.keyboard.press('Escape')
  await page.setViewportSize({width:375,height:812})
  await capture('basic-mobile')
  await button('导入种子').click()
  await button('粘贴链接').click()
  await page.getByLabel('磁力链接',{exact:true}).fill('magnet:?xt=urn:btih:'+template.v1)
  assert.equal(await button('开始导入').isDisabled(),true)
}
