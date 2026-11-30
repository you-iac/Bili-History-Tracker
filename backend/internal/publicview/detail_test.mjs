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
