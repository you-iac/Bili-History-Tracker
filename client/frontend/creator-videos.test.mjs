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
function harness(t,count,handler,download){
  const originals={document:globalThis.document,window:globalThis.window,localStorage:globalThis.localStorage};
  const elements=new Map(),calls=[],notices=[],followed=new Set(),items=Array.from({length:count},(_,i)=>({id:'BV-test-'+i,kind:'video',name:'视频 '+i}));
  const $=id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);};
  globalThis.document={getElementById:$,createElement:tag=>new Element(tag),createDocumentFragment:()=>new Element('fragment')};
  globalThis.window={addEventListener(){},dispatchEvent(){}};
  globalThis.localStorage={getItem:()=> 'compact'};
  t.after(()=>Object.assign(globalThis,originals));
  const api=async(path,options)=>{
    calls.push({path,options});
    if(path==='/api/downloads/quick')return download(JSON.parse(options.body),options.method);
    if(path==='/api/follows/batch'){
      const {ids,creator_id}=JSON.parse(options.body);
      assert.equal(creator_id,'123');assert.ok(ids.length>0&&ids.length<=10);
      const reply=await handler?.(ids,calls.filter(c=>c.path===path).length);
      const data=reply??{results:ids.map(id=>({id,ok:true}))};
      for(const result of data.results||[])if(result.ok)followed.add(result.id);
      return data;
    }
    assert.match(path,/^\/api\/creator-videos\//);
    const visible=path.includes('scope=discovered')?items.filter(item=>!followed.has(item.id)):items.filter(item=>followed.has(item.id)).map(item=>({id:item.id,summary:item}));
    return {catalog:{items:visible.slice(0,30),page:1,total:visible.length,limit:30},job:{state:'complete',count:items.length,total:items.length,message:'完成'},configured:true};
  };
  const ui=initCreatorVideos({api,notify:(...args)=>notices.push(args),onChanged:async()=>{},images:{show(){}},onAdd:()=>assert.fail('single follow used')});
  ui.setConnected(true);
  const open=async()=>{ui.show('123');await flush();await $('creator-videos-discovered').click();await flush();};
  return {ui,$,calls,notices,items,followed,open,batches:()=>calls.filter(c=>c.path==='/api/follows/batch').map(c=>JSON.parse(c.options.body).ids)};
}

test('UP 两个列表都能按 BV 原地下载，刷新后仍防连点，不触发关注或重新扫描',async t=>{
  const pending=deferred(),sent=[];
  const h=harness(t,2,null,(body,method)=>{sent.push({body,method});return pending.promise;});
  h.followed.add(h.items[0].id);
  const rows=h.$('creator-videos-rows'),download=()=>rows.querySelector('.card-download');
  h.ui.show('123');await flush();
  assert.ok(download());
  const first=download().click();
  assert.ok(download().disabled);
  await h.$('creator-videos-followed').click();await flush();
  assert.ok(download().disabled);
  download().click();
  await h.$('creator-videos-discovered').click();await flush();
  assert.equal(download().disabled,false);
  const second=download().click();
  assert.deepEqual(sent,[0,1].map(i=>({body:{BV:h.items[i].id},method:'POST'})));
  pending.resolve({existing:false,status:'等待中'});await Promise.all([first,second]);
  assert.equal(rows.querySelector('.card-queued').hidden,false);
  assert.equal(rows.querySelector('.card-queued').href,'#downloads');
  assert.equal(h.followed.size,1);
  assert.equal(h.calls.filter(c=>c.options?.method==='POST').length,2);
  assert.deepEqual(h.notices,[]);
});

test('下载失败只提示当前卡片，允许重试，已有任务与迟到结果独立显示',async t=>{
  const late=deferred();let n=0;
  const h=harness(t,2,null,async()=>{
    if(++n===1)throw Error('请配置 Cookie');
    if(n===2)return {existing:true,status:'已暂停'};
    return late.promise;
  });
  await h.open();
  const rows=h.$('creator-videos-rows'),buttons=()=>rows.querySelectorAll('.card-download');
  await buttons()[0].click();
  assert.match(rows.querySelector('.card-download-error').textContent,/Cookie/);
  assert.equal(buttons()[0].disabled,false);
  await buttons()[0].click();
  assert.match(rows.querySelector('.card-queued').textContent,/已暂停/);
  const task=buttons()[1].click();h.ui.leave();await h.open();
  late.resolve({existing:false});await task;
  assert.ok(rows.querySelectorAll('.card-queued').every(el=>el.hidden));
  assert.ok(buttons().every(el=>!el.disabled));
  assert.deepEqual(h.notices,[]);
});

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
