// sqlite-browser.cjs 驱动显式启用的真实网页迁移验收；不访问真实平台或用户档案。
const fs=require('node:fs'),path=require('node:path');
const {chromium}=require(process.env.BHT_PLAYWRIGHT_PATH || 'playwright');
(async()=>{
 const ready=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));
 const origin=new URL(ready.url).origin;
 const browser=await chromium.launch({channel:'msedge',headless:true,args:['--no-proxy-server']});
 const page=await browser.newPage({viewport:{width:1280,height:900}});
 const check=(ok,message)=>{if(!ok)throw Error(message)};
 let result;
 try{
  await page.route('**/*',route=>new URL(route.request().url()).origin===origin?route.continue():route.abort());
  await page.goto(ready.url);await page.waitForFunction(()=>!document.querySelector('#open-follow-dialog').disabled);
  await page.locator('a[data-view=creators]').click();
  await page.waitForFunction(()=>document.querySelectorAll('#follow-rows .entity-card').length===20);
  await page.selectOption('#library-sort','added');
  await page.waitForFunction(()=>document.querySelector('#library-loading').hidden&&!document.querySelector('#library-next').disabled);
  await page.locator('#library-next').click();
  await page.waitForFunction(()=>document.querySelector('#library-page').textContent.includes('2 /')||document.querySelector('#library-page').textContent.includes('第 2'));
  async function search(value){await page.locator('#library-query').fill(value);await page.locator('#library-search button').click();await page.waitForFunction(()=>document.querySelector('#library-loading').hidden);}
  await search('5');await page.waitForFunction(()=>document.querySelectorAll('#follow-rows .entity-card').length===1);
  check((await page.locator('#follow-rows .entity-id').textContent()).includes('UID 5'),'exact search mismatch');
  async function add(id){await page.locator('#open-follow-dialog').click();await page.locator('#follow-input').fill(id);await page.locator('#follow-form button[type=submit]').click();await page.waitForFunction(()=>!document.querySelector('#follow-dialog').open);}
  await add('999');
  const exists=await page.evaluate(()=>fetch('/api/follows?kind=creator&q=999').then(r=>r.json()));check(exists.total===1,'new follow not persisted');
  await search('999');await page.waitForFunction(()=>document.querySelectorAll('#follow-rows .entity-card').length===1);
  await page.locator('#follow-rows summary').click();await page.locator('#follow-rows button').filter({hasText:'取消关注'}).click();
  await page.waitForFunction(()=>document.querySelectorAll('#follow-rows .entity-card').length===0);
  await page.locator('a[data-view=settings]').click();await page.locator('#data-directory').fill(ready.target);
  page.once('dialog',dialog=>dialog.accept());await page.locator('#save-directory').click();
  await page.waitForFunction(target=>document.querySelector('#directory-current').textContent===target,ready.target);
  await page.locator('a[data-view=creators]').click();await add('1000');
  const data=await page.evaluate(()=>fetch('/api/overview').then(r=>r.json()));check(data.creators===41,'post-switch write missing');
  await page.setViewportSize({width:390,height:844});
  await page.waitForFunction(()=>document.querySelector('#sidebar').getBoundingClientRect().right<=0.1&&document.documentElement.scrollWidth<=innerWidth);
  await page.screenshot({path:path.join(path.dirname(process.argv[2]),'sqlite-mobile.png'),fullPage:true});
  result={ok:true,checks:['legacy-json','page-two','exact-search','add','remove','snapshot-switch','post-switch-write','mobile-layout']};
 }catch(error){result={ok:false,error:error.stack};await page.screenshot({path:path.join(path.dirname(process.argv[2]),'sqlite-error.png'),fullPage:true}).catch(()=>{});}
 await page.evaluate(async result=>{await fetch('/sqlite-browser-result',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(result)});},result).catch(()=>{});
 await browser.close();console.log(JSON.stringify(result));if(!result.ok)process.exitCode=1;
})().catch(error=>{console.error(error);process.exitCode=1});
