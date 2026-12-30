// 详情直接导入Agent纯展示模块，验证读取边界、超时、快照差异和图片白名单。
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readJSON,imageURL} from './assets/detail.mjs';
import {snapshotChanges} from '../../../client/frontend/view.mjs';
test('详情只发送GET并检查业务码，不把HTTP200限流当成功',async()=>{
 let request;const data=await readJSON('https://bht.example/api/detail/creator/1',{fetcher:async(url,options)=>{request={url,options};return Response.json({ok:true,record:{seq:1}})}});
 assert.equal(data.record.seq,1);assert.equal(request.options.method,'GET');assert.equal(request.options.headers.Accept,'application/json');
 await assert.rejects(readJSON('/api/detail/creator/1',{fetcher:async()=>Response.json({ok:false,code:'RATE_LIMITED'})}),/较频繁/);
 await assert.rejects(readJSON('/api/detail/creator/1',{fetcher:async()=>new Response('<html>error</html>')}),/重试/);
});
test('详情超时不依赖fetch取消，外部取消可提前收尾',async()=>{
 await assert.rejects(readJSON('/api/detail/creator/1',{timeout:15,fetcher:()=>new Promise(()=>{})}),/超时/);
 const controller=new AbortController();const pending=readJSON('/api/detail/creator/1',{signal:controller.signal,fetcher:()=>new Promise(()=>{})});controller.abort();await assert.rejects(pending,/取消/);
});
test('复用Agent稳定字段对比，计数变化不伪造内容变化',()=>{
 assert.deepEqual(snapshotChanges('creator',{card:{name:'作者'},follower:1},{card:{name:'作者'},follower:9}),[]);
 assert.deepEqual(snapshotChanges('video',{title:'旧标题',stat:{view:1}},{title:'新标题',stat:{view:9}}).map(x=>x.key),['title']);
 assert.equal(imageURL('//i0.hdslb.com/a'),'https://i0.hdslb.com/a');assert.equal(imageURL('https://hdslb.com.evil/a'),'');assert.equal(imageURL('https://x@i0.hdslb.com/a'),'');
});
test('从浏览器缓存恢复时只重发被取消的请求并保留原参数',async t=>{
 const {setImmediate:flush}=await import('node:timers/promises');
 class Element extends EventTarget{
  dataset={};classList={toggle(){}};disabled=false;value='30';
  append(){} replaceChildren(){} setAttribute(){}
 }
 const nodes=new Map(),get=id=>{if(!nodes.has(id))nodes.set(id,new Element());return nodes.get(id);};
 const retries=Object.fromEntries(['saved','history','versions'].map(part=>[part,Object.assign(new Element(),{dataset:{retry:part}})]));
 const retryPart=selector=>selector.match(/data-retry="?([a-z]+)/)?.[1];
 const root={dataset:{detailKind:'video',detailId:'BV1'},querySelector:selector=>retries[retryPart(selector)],querySelectorAll:selector=>selector==='[data-retry]'?Object.values(retries):[root.querySelector(selector)].filter(Boolean)};
 const browser=new EventTarget(),lifecycle=(type,persisted)=>browser.dispatchEvent(Object.assign(new Event(type),{persisted}));
 const calls=[];
 t.mock.method(globalThis,'fetch',(url,{signal})=>new Promise(resolve=>calls.push({url,signal,resolve})));
 globalThis.window=browser;
 globalThis.document={querySelector:()=>root,getElementById:get,createDocumentFragment:()=>new Element(),createElement:()=>new Element()};
 t.after(()=>{lifecycle('pagehide',false);delete globalThis.window;delete globalThis.document;});
 await import('./assets/detail.mjs?test-bfcache');
 await flush();
 const base='/api/detail/video/BV1';
 lifecycle('pageshow',false);
 await flush();
 assert.deepEqual(calls.map(c=>c.url),[base+'/saved',base+'?days=30',base+'/versions']);
 calls[0].resolve(Response.json({ok:true,item:{name:'已加载',metric:39,comment_count:0}}));
 calls[2].resolve(Response.json({ok:true,items:[{seq:9}],has_more:true,next_before:9}));
 await flush();
 assert.equal(get('detail-name').textContent,'已加载');
 assert.equal(get('detail-comments').textContent,'0');
 get('detail-series').value='comments';
 get('detail-series').dispatchEvent(new Event('change'));
 assert.equal(get('detail-chart-title').textContent,'评论数变化');
 assert.equal(calls.length,3);
 assert.equal(retries.saved.disabled,false);
 get('detail-days').value='90';
 get('detail-days').dispatchEvent(new Event('change'));
 get('detail-older').dispatchEvent(new Event('click'));
 await flush();
 assert.deepEqual(calls.slice(3).map(c=>c.url),[base+'?days=90',base+'/versions?before=9']);
 lifecycle('pagehide',true);
 await flush();
 assert.ok(calls.slice(3).every(c=>c.signal.aborted));
 lifecycle('pageshow',true);
 lifecycle('pageshow',true);
 await flush();
 assert.deepEqual(calls.slice(5).map(c=>c.url),[base+'?days=90',base+'/versions?before=9']);
 assert.ok(calls.slice(5).every(c=>!c.signal.aborted));
 calls[5].resolve(Response.json({ok:false,code:'RATE_LIMITED'}));
 calls[6].resolve(Response.json({ok:false,code:'RATE_LIMITED'}));
 await flush();
 assert.match(get('history-message').textContent,/访问较频繁/);
 assert.equal(retries.history.disabled,false);
 assert.equal(retries.versions.disabled,false);
 assert.equal(get('detail-older').disabled,false);
 // 非缓存恢复不能重发，也不能让后续生命周期误用上一次保存的请求。
 get('detail-days').dispatchEvent(new Event('change'));
 await flush();
 const beforeExit=calls.length;
 lifecycle('pagehide',false);
 lifecycle('pageshow',false);
 await flush();
 assert.equal(calls.length,beforeExit);
 assert.equal(calls.at(-1).signal.aborted,true);
});
