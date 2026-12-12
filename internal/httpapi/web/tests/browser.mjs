import { chromium } from 'playwright-core'
import { strict as assert } from 'node:assert'
import { mkdirSync } from 'node:fs'
import { features } from './features.mjs'

const base = new URL(process.argv[2])
assert.equal(base.hostname, '127.0.0.1')
const browser = await chromium.launch({
  headless:true, args:['--disable-background-networking'],
  ...(process.env.MH_CHROME_PATH ? { executablePath:process.env.MH_CHROME_PATH } : {channel:'chrome'})
})
const errors=[]
mkdirSync('web/.test',{recursive:true})
try {
  const page=await browser.newPage({viewport:{width:1440,height:900}})
  page.setDefaultTimeout(6000)
  page.on('pageerror',e=>errors.push(String(e)))
  page.on('console',e=>{
    if(e.type()!=='error'||e.text().includes('401'))return
    if(e.location().url===base.origin+'/api/session'&&e.text().includes('404'))return
    errors.push(e.text())
  })
  await page.route('**/*',route=>new URL(route.request().url()).origin===base.origin?route.continue():route.abort())
  const byName=(name)=>page.getByRole('button',{name,exact:true})
  const checkWidth=async()=>assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true)
  const capture=async(name)=>{await checkWidth(); await page.screenshot({path:'web/.test/'+name+'.png',animations:'disabled'})}
  await page.goto(base.href)
  await page.getByPlaceholder('API 令牌').fill('fixture-token')
  await byName('登录').click()
  await page.getByText('Ubuntu & Linux <23.04> · 桌面版',{exact:true}).waitFor()
  await capture('catalog')
  await page.locator('.item').click()
  await page.getByText('ubuntu-23.04-desktop-amd64.iso').waitFor()
  await capture('detail')
  await page.keyboard.press('Escape')
  await page.getByPlaceholder('搜索名称或 InfoHash').fill('NoMatch')
  await byName('搜索').click()
  await page.getByText('未找到匹配的种子').waitFor()
  await byName('清除搜索与筛选').click()
  await page.locator('.item').waitFor()
  await page.setViewportSize({width:375,height:812})
  await capture('phone')
  await byName('导入种子').click()
  await byName('粘贴链接').click()
  await page.getByLabel('磁力链接',{exact:true}).fill('magnet:?xt=urn:btih:443c7602b4fde83d1154d6d9da48808418b181b6')
  await byName('开始导入').click()
  await page.getByText('已接收 1 项，拒绝 0 项').waitFor()
  await capture('upload')
  await byName('完成').click()
  await byName('运行状态').click()
  await page.getByText('采集队列').waitFor()
  await capture('status')
  await page.setViewportSize({width:1440,height:900})
  await capture('dashboard')
  await byName('退出登录').click()
  await byName('登录').waitFor()
  await features(page,base,capture)
  assert.deepEqual(errors,[])
} finally {await browser.close()}
