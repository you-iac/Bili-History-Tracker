// uploads-browser.cjs 验证分组排序、关注最新视频不跨页、图片、展开与两层分页及移动布局。
const fs=require('node:fs'),path=require('node:path');
const {chromium}=require(process.env.BHT_PLAYWRIGHT_PATH||'playwright');
(async()=>{
 const manifest=process.argv[2],ready=JSON.parse(fs.readFileSync(manifest,'utf8')),origin=new URL(ready.url).origin;
 const browser=await chromium.launch({channel:'msedge',headless:true,args:['--no-proxy-server']});
 const page=await browser.newPage({viewport:{width:1280,height:1000}}),errors=[],imageReads=[];page.on('pageerror',e=>errors.push(e.message));
 page.on('request',request=>{if(request.url().startsWith(origin+'/api/images/'))imageReads.push(request.url());});
 const group=id=>page.locator(`.uploads-group[data-creator-id="${id}"]`);
 const waitPhotos=async locator=>{await locator.locator('.remote-image img').first().waitFor();await page.waitForFunction(selector=>{const imgs=[...document.querySelectorAll(selector+' .remote-image img')];return imgs.length>=6&&imgs.every(img=>img.complete&&img.naturalWidth>0);},'.uploads-group[data-creator-id="123"]');};
 let result;
 try{
  await page.route('**/*',route=>{
   const url=new URL(route.request().url());if(url.origin===origin)return route.continue();
   if(url.hostname==='i0.hdslb.com')return route.fulfill({contentType:'image/svg+xml',body:'<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"><defs><linearGradient id="g"><stop stop-color="#4b79c8"/><stop offset="1" stop-color="#9fbedf"/></linearGradient></defs><rect width="320" height="180" fill="url(#g)"/><circle cx="240" cy="45" r="25" fill="#fff" opacity=".5"/><path d="M0 180L110 70L205 180M120 180L235 95L320 180" fill="#284f92" opacity=".55"/></svg>'});
   return route.abort();
  });
  const token=new URLSearchParams(new URL(ready.url).hash.slice(1)).get('token');
  const auth=await page.request.post(origin+'/api/session',{data:{token},headers:{Origin:origin}});if(auth.status()!==200)throw Error('fixture authentication failed');
  await page.goto(origin+'/#new-uploads');await page.waitForFunction(()=>!document.querySelector('#open-follow-dialog').disabled);
  await page.waitForFunction(()=>document.querySelectorAll('#uploads-rows>.uploads-group').length===20);
  await page.waitForFunction(()=>document.querySelector('#uploads-page').textContent.includes('23 位 UP')&&document.querySelector('#uploads-page').textContent.includes('50 条'));
  if(await page.locator('.uploads-group-panel:not([hidden])').count())throw Error('groups should start collapsed');
  await group('1001').scrollIntoViewIfNeeded();await page.waitForFunction(()=>document.querySelector('.uploads-group[data-creator-id="1001"] .entity-avatar img')?.naturalWidth>0);
  if(!imageReads.some(url=>url.includes('/creator/1001')))throw Error('uncached avatar was not resolved');
  await page.locator('#uploads-next').click();await page.waitForFunction(()=>document.querySelectorAll('#uploads-rows>.uploads-group').length===3);
  await page.locator('#uploads-sort').selectOption('title');await page.waitForFunction(()=>document.querySelector('#uploads-page').textContent.includes('第 1 页')&&document.querySelector('#uploads-rows>.uploads-group')?.dataset.creatorId==='1001');
  await page.locator('#uploads-next').click();await page.waitForFunction(()=>document.querySelectorAll('#uploads-rows>.uploads-group').length===3&&document.querySelector('.uploads-group[data-creator-id="123"]'));
  await page.locator('#uploads-previous').click();await page.waitForFunction(()=>document.querySelectorAll('#uploads-rows>.uploads-group').length===20);
  await page.locator('#uploads-sort').selectOption('popular');await page.waitForFunction(()=>document.querySelector('#uploads-rows>.uploads-group')?.dataset.creatorId==='1022'&&document.querySelector('#uploads-sort-note').textContent.includes('未知粉丝数排在最后'));
  await page.locator('#uploads-sort').selectOption('count');await page.waitForFunction(()=>document.querySelector('#uploads-rows>.uploads-group')?.dataset.creatorId==='123'&&document.querySelector('#uploads-sort-note').textContent.includes('位置可能变化'));
  await page.locator('#uploads-sort').selectOption('published');await page.waitForFunction(()=>document.querySelector('#uploads-sort-note').textContent.includes('不改变排序时间'));
  await group('123').locator('.uploads-toggle').click();await page.waitForFunction(()=>document.querySelectorAll('.uploads-group[data-creator-id="123"] .video-row').length===5);await waitPhotos(group('123'));
  const title=await group('123').locator('.video-row .entity-title').first().textContent();if(!title.includes('<script>'))throw Error('video title was not plain text');
  if(!imageReads.some(url=>url.includes('/video/BV17x411w7K1')))throw Error('uncached video cover was not resolved');
  await group('123').locator('.video-row button').first().click();await page.waitForFunction(()=>document.querySelector('#uploads-page').textContent.includes('49 条')&&document.querySelector('.uploads-group[data-creator-id="123"] .uploads-toggle').textContent.includes('27 条'));
  if(await page.locator('#uploads-rows>.uploads-group').first().getAttribute('data-creator-id')!=='123')throw Error('following newest video moved its creator to another page');
  if(await group('123').locator('.uploads-toggle').getAttribute('aria-expanded')!=='true')throw Error('following newest video collapsed the group');
  await group('123').locator('.uploads-child-footer button').last().click();await page.waitForFunction(()=>document.querySelector('.uploads-group[data-creator-id="123"] .uploads-child-footer span').textContent.includes('6–10'));
  await page.locator('#uploads-check').click();await page.waitForFunction(()=>document.querySelector('.uploads-group[data-creator-id="123"] .uploads-child-footer span').textContent.includes('6–10')&&document.querySelector('.uploads-group[data-creator-id="123"] .uploads-toggle').getAttribute('aria-expanded')==='true');
  await group('123').locator('.video-row button').first().click();await page.waitForFunction(()=>document.querySelector('#uploads-page').textContent.includes('48 条')&&document.querySelector('.uploads-group[data-creator-id="123"] .uploads-toggle').textContent.includes('26 条'));
  if(await group('123').locator('.uploads-toggle').getAttribute('aria-expanded')!=='true')throw Error('follow collapsed open group');
  await group('123').locator('.uploads-child-footer button').first().click();await page.waitForFunction(()=>document.querySelector('.uploads-group[data-creator-id="123"] .uploads-child-footer span').textContent.includes('1–5'));
  await waitPhotos(group('123'));
  await page.screenshot({path:path.join(path.dirname(manifest),'uploads-desktop.png'),fullPage:true});
  await page.setViewportSize({width:390,height:844});await page.waitForFunction(()=>document.querySelector('#sidebar').getBoundingClientRect().right<=0);
  await page.locator('#menu-toggle').click();await page.waitForFunction(()=>document.querySelector('#sidebar').getBoundingClientRect().left>=0);await page.locator('a[data-view="new-uploads"]').click();await page.waitForFunction(()=>document.querySelector('#sidebar').getBoundingClientRect().right<=0);
  await waitPhotos(group('123'));await page.screenshot({path:path.join(path.dirname(manifest),'uploads-mobile.png'),fullPage:true});
  if(!await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1))throw Error('mobile horizontal overflow');
  await page.locator('#uploads-query').fill('新投稿 U');await page.locator('#uploads-search button').click();await page.waitForFunction(()=>document.querySelectorAll('#uploads-rows>.uploads-group').length===1);
  await group('123').locator('.uploads-toggle').click();await page.waitForFunction(()=>document.querySelectorAll('.video-row').length===1);
  await page.evaluate(()=>fetch('/uploads-browser-reconfigure',{method:'POST'}));await page.locator('#uploads-search button').click();await page.waitForFunction(()=>document.querySelector('#uploads-range').textContent.includes('14 天')&&document.querySelector('#uploads-range').textContent.includes('24 小时'));
  if(!await page.locator('#uploads-check').isDisabled())throw Error('disabled config not applied');
  await page.evaluate(()=>fetch('/uploads-browser-reconfigure?invalid=1',{method:'POST'}));await page.locator('#uploads-search button').click();await page.waitForFunction(()=>document.querySelector('#uploads-state').textContent.includes('配置未生效'));
  if(errors.length)throw Error(errors.join('\n'));result={OK:true,Error:''};
 }catch(error){await page.screenshot({path:path.join(path.dirname(manifest),'uploads-failure.png'),fullPage:true}).catch(()=>{});result={OK:false,Error:(error.stack||String(error))+'\n'+await page.locator('body').innerText()};}
 try{await page.request.post(origin+'/uploads-browser-result',{data:result});}finally{await browser.close();}
 console.log(JSON.stringify(result));if(!result.OK)process.exitCode=1;
})().catch(error=>{console.error(error);process.exitCode=1});
