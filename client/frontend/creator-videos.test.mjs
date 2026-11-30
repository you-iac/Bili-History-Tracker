// creator-videos.test.mjs 验证本页批量串行、尾项续传、失败卡片与迟到应答隔离。
import test from 'node:test';
import assert from 'node:assert/strict';
import {initCreatorVideos} from './creator-videos.js';

class Element {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.dataset={};this.attributes={};this.listeners={};this.value='';}
  append(...items){for(const item of items){if(item.tagName==='fragment')this.append(...item.children);else this.children.push(item);}}
  replaceChildren(...items){this.children=[];this.append(...items);}
  setAttribute(key,value){this.attributes[key]=value;}
  addEventListener(name,fn){this.listeners[name]=fn;}
  click(){if(!this.disabled)return this.listeners.click?.({target:this});}
  querySelectorAll(selector){return this.children.flatMap(el=>[...(selector.split(',').includes(el.tagName)||selector==='.'+el.className?[el]:[]),...el.querySelectorAll(selector)]);}
  querySelector(selector){return this.querySelectorAll(selector)[0];}
}
const flush=()=>new Promise(resolve=>setImmediate(resolve));
const deferred=()=>{let resolve;const promise=new Promise(a=>{resolve=a;});return {promise,resolve};};
function harness(t,count,handler){
  const originals={document:globalThis.document,window:globalThis.window,localStorage:globalThis.localStorage};
  const elements=new Map(),calls=[],notices=[],followed=new Set(),items=Array.from({length:count},(_,i)=>({id:'BV-test-'+i,kind:'video',name:'视频 '+i}));
  const $=id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);};
  globalThis.document={getElementById:$,createElement:tag=>new Element(tag),createDocumentFragment:()=>new Element('fragment')};
  globalThis.window={addEventListener(){},dispatchEvent(){}};
  globalThis.localStorage={getItem:()=> 'compact'};
  t.after(()=>Object.assign(globalThis,originals));
  const api=async(path,options)=>{
    calls.push({path,options});
    if(path==='/api/follows/batch'){
      const {ids,creator_id}=JSON.parse(options.body);
      assert.equal(creator_id,'123');assert.ok(ids.length>0&&ids.length<=10);
      const reply=await handler?.(ids,calls.filter(c=>c.path===path).length);
      const data=reply??{results:ids.map(id=>({id,ok:true}))};
      for(const result of data.results||[])if(result.ok)followed.add(result.id);
      return data;
    }
    assert.match(path,/^\/api\/creator-videos\//);
    const visible=path.includes('scope=discovered')?items.filter(item=>!followed.has(item.id)):[];
    return {catalog:{items:visible.slice(0,30),page:1,total:visible.length,limit:30},job:{state:'complete',count:items.length,total:items.length,message:'完成'},configured:true};
  };
  const ui=initCreatorVideos({api,notify:(...args)=>notices.push(args),onChanged:async()=>{},images:{show(){}},onAdd:()=>assert.fail('single follow used')});
  ui.setConnected(true);
  const open=async()=>{ui.show('123');await flush();await $('creator-videos-discovered').click();await flush();};
  return {ui,$,calls,notices,items,followed,open,batches:()=>calls.filter(c=>c.path==='/api/follows/batch').map(c=>JSON.parse(c.options.body).ids)};
}

test('30项只发3批，串行等待确认；重复点击无请求，期间保留进度，不显示汇总',async t=>{
  const first=deferred();const h=harness(t,30,(_ids,n)=>n===1?first.promise:undefined);await h.open();
  const task=h.$('creator-videos-follow-page').click();await flush();
  assert.equal(h.batches().length,1);assert.equal(h.$('creator-videos-follow-page').disabled,true);
  assert.equal(h.$('creator-videos-follow-page').textContent,'关注中 0/30');
  assert.equal(h.$('creator-videos-rows').children.length,30);
  h.$('creator-videos-follow-page').click();assert.equal(h.batches().length,1);
  first.resolve();await task;
  assert.deepEqual(h.batches().map(ids=>ids.length),[10,10,10]);
  assert.equal(h.followed.size,30);assert.equal(h.$('creator-videos-follow-page').disabled,true);assert.deepEqual(h.notices,[]);
});

test('小于10的服务器上限继续尾项，失败留卡片；再次点击与补入的新项一起提交',async t=>{
  let retry=false;
  const h=harness(t,8,ids=>({results:ids.map((id,i)=>i>=3?{id,ok:false,ignored:true}:id==='BV-test-1'&&!retry?{id,ok:false,error:'服务器已暂停'}:{id,ok:true})}));
  await h.open();await h.$('creator-videos-follow-page').click();
  assert.deepEqual(h.batches().map(ids=>ids.length),[8,5,2]);
  assert.equal(h.batches().flat().filter(id=>id==='BV-test-1').length,1);
  assert.equal(h.$('creator-videos-rows').children.length,1);
  assert.equal(h.$('creator-videos-rows').querySelector('.follow-error').textContent,'服务器已暂停');
  assert.equal(h.$('creator-videos-follow-page').disabled,false);assert.deepEqual(h.notices,[]);
  h.items.push({id:'BV-new',kind:'video',name:'新项'});await h.ui.tick();
  // 主动重读当前未关注视图，让新项进入本页；错误在重读后仍保留。
  await h.$('creator-videos-discovered').click();await flush();retry=true;
  await h.$('creator-videos-follow-page').click();
  assert.deepEqual(h.batches().at(-1),['BV-test-1','BV-new']);assert.equal(h.followed.size,9);
  assert.deepEqual(h.notices,[]);
});

test('某批传输失败仍处理后续批次；全ignored或畸形应答有界结束，按钮恢复',async t=>{
  for(const mode of ['transport','ignored','malformed']){
    const h=harness(t,30,(ids,n)=>{
      if(n!==2)return;
      if(mode==='transport')throw Error('连接中断');
      return {results:mode==='ignored'?ids.map(id=>({id,ok:false,ignored:true})):[]};
    });
    await h.open();await h.$('creator-videos-follow-page').click();
    assert.equal(h.batches().length,3);assert.equal(h.followed.size,20);
    assert.equal(h.$('creator-videos-rows').querySelectorAll('.follow-error').length,10);
    assert.equal(h.$('creator-videos-follow-page').disabled,false);assert.deepEqual(h.notices,[]);
  }
});

test('离开并重新打开同一UP，旧应答不继续旧批次或污染新列表',async t=>{
  const pending=deferred();const h=harness(t,30,()=>pending.promise);await h.open();
  const task=h.$('creator-videos-follow-page').click();await flush();h.ui.leave();await h.open();
  pending.resolve({results:h.batches()[0].map(id=>({id,ok:false,error:'旧请求失败'}))});await task;
  assert.equal(h.batches().length,1);assert.equal(h.$('creator-videos-rows').querySelectorAll('.follow-error').length,0);
  assert.equal(h.$('creator-videos-follow-page').disabled,false);
});
