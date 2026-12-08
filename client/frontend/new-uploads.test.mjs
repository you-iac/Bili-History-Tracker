// new-uploads.test.mjs 验证折叠、局部分页、轮询保留和迟到响应；实际图片加载另有浏览器验收。
import test from 'node:test';
import assert from 'node:assert/strict';
import {initNewUploads} from './new-uploads.js';

class Element {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.dataset={};this.attributes={};this.listeners={};this.className='';this.isConnected=true;this.classList={add:name=>{this.className+=' '+name;},contains:name=>this.className.split(/\s+/).includes(name)};}
  append(...items){for(const item of items){if(item.tagName==='fragment'){this.append(...[...item.children]);continue;}item.remove();this.children.push(item);item.parent=this;item.isConnected=true;}}
  insertBefore(item,before){if(item===before)return;item.remove();const i=before?this.children.indexOf(before):this.children.length;this.children.splice(i,0,item);item.parent=this;item.isConnected=true;}
  remove(){if(this.parent){const i=this.parent.children.indexOf(this);if(i>=0)this.parent.children.splice(i,1);this.parent=null;}this.isConnected=false;}
  replaceChildren(...items){for(const child of this.children)child.parent=null;this.children=[];this.append(...items);}
  setAttribute(key,value){this.attributes[key]=value;}
  addEventListener(name,fn){this.listeners[name]=fn;}
  matches(selector){if(selector.startsWith('.'))return this.classList.contains(selector.slice(1));if(selector==='button[data-video-id]')return this.tagName==='button'&&Object.hasOwn(this.dataset,'videoId');return this.tagName===selector;}
  querySelectorAll(selector){const found=[];for(const child of this.children){if(child.matches(selector))found.push(child);found.push(...child.querySelectorAll(selector));}return found;}
  querySelector(selector){return this.querySelectorAll(selector)[0]||null;}
  click(){if(!this.disabled)return this.listeners.click?.({target:this});}
}
const flush=async()=>{for(let i=0;i<8;i++)await new Promise(resolve=>setImmediate(resolve));};
const deferred=()=>{let resolve;const promise=new Promise(done=>{resolve=done;});return {promise,resolve};};
const video=(id,title=id)=>({id,title,published_at:1796540000,creator_id:'1',cover:'https://i0.hdslb.com/video.jpg',views:42});
const group=(id,count)=>({item:{id,kind:'creator',name:'UP '+id,cover:'https://i0.hdslb.com/avatar.jpg'},new_count:count,latest_published_at:1796540000});
function parent(groups){return {configured:true,catalog:{items:groups,total:groups.length,video_total:groups.reduce((n,g)=>n+g.new_count,0),page:1,limit:20,coverage:{creators:groups.length,fresh:groups.length},config:{new_uploads:{enabled:true,lookback_days:7,check_interval_hours:12}}}};}
function harness(t,handler){
  const old={document:globalThis.document,IntersectionObserver:globalThis.IntersectionObserver,setInterval:globalThis.setInterval,clearInterval:globalThis.clearInterval};
  const elements=new Map(),timers=new Map(),calls=[],notices=[];let timer=0;
  const $=id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);};
  globalThis.document={getElementById:$,createElement:tag=>new Element(tag),createDocumentFragment:()=>new Element('fragment')};
  globalThis.IntersectionObserver=class{observe(){}unobserve(){}};
  globalThis.setInterval=fn=>{timers.set(++timer,fn);return timer;};globalThis.clearInterval=id=>timers.delete(id);
  const ui=initNewUploads({api:async(path,options={})=>{calls.push({path,options});return handler(path,options);},notify:(...args)=>notices.push(args)});
  t.after(()=>{ui.leave();Object.assign(globalThis,old);});
  return {$,ui,calls,notices,async tick(){for(const fn of timers.values())fn();await flush();},groups:()=>$('uploads-rows').querySelectorAll('.uploads-group')};
}

test('按 UP 折叠显示，展开才读五条视频，局部翻页与轮询保留展开状态',async t=>{
  const rows=Array.from({length:6},(_,i)=>video('video'+i));
  const h=harness(t,path=>{const url=new URL(path,'http://agent');if(url.pathname.endsWith('/videos')){const page=Number(url.searchParams.get('page'));return {items:rows.slice((page-1)*5,page*5),page,limit:5,total:rows.length};}return parent([group('1',6)]);});
  await h.ui.show();assert.equal(h.calls.length,0);h.ui.setConnected(true);await flush();
  const root=h.groups()[0],toggle=root.querySelector('.uploads-toggle');assert.equal(toggle.attributes['aria-expanded'],'false');assert.match(toggle.textContent,/6 条/);assert.equal(h.calls.length,1);
  toggle.click();await flush();assert.equal(root.querySelectorAll('.video-row').length,5);assert.match(h.calls.at(-1).path,/limit=5/);
  root.querySelector('.uploads-child-footer').children[2].click();await flush();assert.equal(root.querySelectorAll('.video-row').length,1);
  await h.tick();assert.equal(h.groups()[0],root);assert.equal(toggle.attributes['aria-expanded'],'true');assert.equal(root.querySelectorAll('.video-row').length,1);assert.match(h.calls.at(-1).path,/page=2/);
  toggle.click();const calls=h.calls.length;await h.tick();assert.equal(h.calls.length,calls+1,'collapsed poll only reads groups');assert.equal(toggle.attributes['aria-expanded'],'false');
});

test('显式关注更新 UP 数量，保留展开并移除视频，复用有封面的资料行',async t=>{
  let rows=[video('one','<script>plain text</script>'),video('two')];
  const h=harness(t,(path,options)=>{if(options.method==='POST'){rows=rows.filter(v=>!path.includes('/'+v.id+'/'));return {pending_submission:true};}if(path.includes('/videos?'))return {items:rows,page:1,limit:5,total:rows.length};return parent(rows.length?[group('1',rows.length)]:[]);});
  h.ui.setConnected(true);await h.ui.show();let root=h.groups()[0];root.querySelector('.uploads-toggle').click();await flush();
  assert.equal(root.querySelectorAll('.entity-row-cover').length,3);assert.equal(root.querySelectorAll('.video-row')[0].querySelector('.entity-title').textContent,'<script>plain text</script>');
  root.querySelectorAll('.video-row')[0].querySelector('button').click();await flush();root=h.groups()[0];
  assert.equal(root.querySelector('.uploads-toggle').attributes['aria-expanded'],'true');assert.match(root.querySelector('.uploads-toggle').textContent,/1 条/);assert.equal(root.querySelectorAll('.video-row').length,1);
  assert.match(h.notices[0][0],/保存本地关注/);assert.equal(h.calls.filter(c=>c.options.method==='POST').length,1);
});

test('搜索切换后的旧展开应答不会回写另一位 UP',async t=>{
  const old=deferred();let search='';
  const h=harness(t,path=>{if(path.includes('/1/videos?'))return old.promise;if(path.includes('/2/videos?'))return {items:[video('new')],page:1,total:1};return parent([group(search?'2':'1',1)]);});
  h.ui.setConnected(true);await h.ui.show();h.groups()[0].querySelector('.uploads-toggle').click();await flush();
  search='second';h.$('uploads-query').value=search;h.$('uploads-search').listeners.submit({preventDefault(){}});await flush();h.groups()[0].querySelector('.uploads-toggle').click();await flush();
  old.resolve({items:[video('old')],page:1,total:1});await flush();
  assert.equal(h.groups().length,1);assert.equal(h.groups()[0].dataset.creatorId,'2');assert.equal(h.groups()[0].querySelector('.video-row').querySelector('.entity-title').textContent,'new');
});

test('单个 UP 展开读取失败可重试，折叠后的迟到应答不展开面板',async t=>{
  let count=0;const late=deferred();
  const h=harness(t,path=>{if(!path.includes('/videos?'))return parent([group('1',1)]);if(++count===1)throw Error('模拟读取失败');if(count===2)return {items:[video('retry')],page:1,total:1};return late.promise;});
  h.ui.setConnected(true);await h.ui.show();const root=h.groups()[0],toggle=root.querySelector('.uploads-toggle');toggle.click();await flush();
  assert.equal(root.querySelector('.follow-error').textContent,'模拟读取失败');const retry=root.querySelector('.text-button');assert.equal(retry.hidden,false);retry.click();await flush();assert.equal(root.querySelectorAll('.video-row').length,1);
  await h.tick();toggle.click();late.resolve({items:[video('late')],page:1,total:1});await flush();
  assert.equal(root.querySelector('.uploads-group-panel').hidden,true);assert.equal(root.querySelector('.video-row').querySelector('.entity-title').textContent,'retry');
});

test('最新投稿导致 UP 次序变化时保留节点和展开状态，并按新次序排列',async t=>{
  let order=['1','2','3','4'];
  const h=harness(t,path=>path.includes('/videos?')?{items:[video('one')],page:1,total:1}:parent(order.map(id=>group(id,1))));
  h.ui.setConnected(true);await h.ui.show();const second=h.groups()[1];second.querySelector('.uploads-toggle').click();await flush();
  order=['2','3','1','4'];await h.tick();
  assert.deepEqual(h.groups().map(root=>root.dataset.creatorId),order);
  assert.equal(h.groups()[0],second);assert.equal(second.querySelector('.uploads-toggle').attributes['aria-expanded'],'true');
});

test('轮询期间不重复启动尚未完成的同一 UP 明细请求',async t=>{
  const pending=deferred();let detailCalls=0;
  const h=harness(t,path=>{if(path.includes('/videos?')){detailCalls++;return pending.promise;}return parent([group('1',1)]);});
  h.ui.setConnected(true);await h.ui.show();h.groups()[0].querySelector('.uploads-toggle').click();await flush();await h.tick();await h.tick();
  assert.equal(detailCalls,1);pending.resolve({items:[video('ready')],page:1,total:1});await flush();
  assert.equal(h.groups()[0].querySelector('.video-row').querySelector('.entity-title').textContent,'ready');
});

test('排序作用于完整 UP 列表，切换返回首页，翻页与轮询保留选择',async t=>{
  const h=harness(t,path=>{
    const url=new URL(path,'http://agent'),page=Number(url.searchParams.get('page'));
    const result=parent([group(String(page),2)]);result.catalog.page=page;result.catalog.total=23;return result;
  });
  h.ui.setConnected(true);await h.ui.show();
  assert.equal(h.$('uploads-sort').value,'published');assert.match(h.calls.at(-1).path,/sort=published/);
  h.$('uploads-next').click();await flush();assert.match(h.calls.at(-1).path,/page=2/);
  h.$('uploads-sort').value='count';h.$('uploads-sort').listeners.change();await flush();
  assert.match(h.calls.at(-1).path,/page=1/);assert.match(h.calls.at(-1).path,/sort=count/);assert.match(h.$('uploads-sort-note').textContent,/位置可能变化/);
  h.$('uploads-next').click();await flush();await h.tick();assert.match(h.calls.at(-1).path,/page=2/);assert.match(h.calls.at(-1).path,/sort=count/);
  h.$('uploads-sort').value='title';h.$('uploads-sort').listeners.change();await flush();assert.match(h.calls.at(-1).path,/page=1/);assert.match(h.calls.at(-1).path,/sort=title/);
  h.$('uploads-sort').value='popular';h.$('uploads-sort').listeners.change();await flush();assert.match(h.calls.at(-1).path,/sort=popular/);assert.match(h.$('uploads-sort-note').textContent,/未知粉丝数排在最后/);
  await h.tick();assert.match(h.calls.at(-1).path,/sort=popular/);
});

test('切换排序后迟到的 UP 列表和展开视频不能覆盖新排序结果',async t=>{
  const oldDetail=deferred(),oldGroups=deferred();
  const h=harness(t,path=>{
    if(path.includes('/videos?'))return oldDetail.promise;
    const order=new URL(path,'http://agent').searchParams.get('sort');
    if(order==='count')return oldGroups.promise;
    return parent([group(order==='title'?'2':'1',1)]);
  });
  h.ui.setConnected(true);await h.ui.show();h.groups()[0].querySelector('.uploads-toggle').click();await flush();
  h.$('uploads-sort').value='count';h.$('uploads-sort').listeners.change();await flush();
  h.$('uploads-sort').value='title';h.$('uploads-sort').listeners.change();await flush();
  oldDetail.resolve({items:[video('old')],page:1,total:1});oldGroups.resolve(parent([group('3',1)]));await flush();
  assert.deepEqual(h.groups().map(root=>root.dataset.creatorId),['2']);assert.equal(h.groups()[0].querySelectorAll('.video-row').length,0);assert.equal(h.$('uploads-sort').value,'title');
});
