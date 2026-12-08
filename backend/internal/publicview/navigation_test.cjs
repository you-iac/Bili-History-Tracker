// navigation_test.cjs 覆盖跨模块参数合并、取消隔离及 HTTP200 限流/片段类型校验。
const {test}=require('node:test');
const assert=require('node:assert/strict');
const {stateKey,changeURL,searchURL,createRequests,fetchSection,withDeadline}=require('./assets/navigation.js');
test('只合并被点击参数，旧链接不会覆盖其他模块的最新页码',()=>{
 const current=new URL('https://bht.example/?rank=growth&creators_page=2&updates_page=3&issue=stale&issues_page=2');
 const next=changeURL(current,'/?updates_page=4&rank=popular&issue=unavailable','updates_page');
 assert.equal(next.searchParams.get('rank'),'growth');assert.equal(next.searchParams.get('creators_page'),'2');assert.equal(next.searchParams.get('issue'),'stale');assert.equal(next.searchParams.get('updates_page'),'4');
 const rank=changeURL(current,'/?rank=popular','rank');assert.equal(rank.searchParams.has('creators_page'),false);assert.equal(rank.searchParams.get('updates_page'),'3');
 assert.equal(changeURL(current,'https://evil.example/?rank=growth','rank'),null);assert.equal(changeURL(current,'/manage?rank=growth','rank'),null);assert.equal(changeURL(current,'/','unknown'),null);
});
test('搜索重置作者分页，保留当前排序和其他模块，默认值规范化',()=>{
 const current=new URL('https://bht.example/?creators_page=4&rank=growth&updates_page=2&secret=x');
 const next=searchURL(current,'  观测  ');assert.equal(next.searchParams.get('q'),'观测');assert.equal(next.searchParams.has('creators_page'),false);assert.equal(next.searchParams.get('rank'),'growth');assert.equal(next.searchParams.get('updates_page'),'2');assert.equal(next.searchParams.has('secret'),false);
 assert.equal(stateKey(current,'updates'),stateKey(next,'updates'));assert.notEqual(stateKey(current,'creators'),stateKey(next,'creators'));
});
test('同模块旧请求失效并取消，其他模块仍有效',()=>{
 const r=createRequests(),old=r.start('creators'),updates=r.start('updates'),latest=r.start('creators');
 assert.equal(old.controller.signal.aborted,true);assert.equal(r.current('creators',old),false);assert.equal(r.current('creators',latest),true);assert.equal(r.current('updates',updates),true);
 r.finish('creators',old);assert.equal(r.current('creators',latest),true);r.cancel('updates');assert.equal(updates.controller.signal.aborted,true);
});
test('片段请求只用 GET；限流 JSON、错误状态和错误模块均拒绝',async()=>{
 const url=new URL('https://bht.example/?rank=growth#creators');let seen;
 const html=await fetchSection('creators',url,undefined,async(endpoint,options)=>{seen={endpoint,options};return new Response('<section></section>',{headers:{'Content-Type':'text/html; charset=utf-8','X-Public-Section':'creators'}})});
 assert.equal(html,'<section></section>');assert.equal(seen.endpoint.pathname,'/public/sections/creators');assert.equal(seen.endpoint.search,'?rank=growth');assert.equal(seen.options.method,'GET');
 for(const response of [new Response(JSON.stringify({code:'RATE_LIMITED'}),{headers:{'Content-Type':'application/json'}}),new Response('failure',{status:503}),new Response('<html/>',{headers:{'Content-Type':'text/html','X-Public-Section':'updates'}})]){await assert.rejects(fetchSection('creators',url,undefined,async()=>response));}
});
test('请求不响应abort时，独立截止时间仍结束等待',async()=>{
 const controller=new AbortController();await assert.rejects(withDeadline(()=>new Promise(()=>{}),controller,15),/超时/);assert.equal(controller.signal.aborted,true);
});
test('同模块请求可识别当前参数并合并等待，取消仍能提前结束',async()=>{
 const requests=createRequests(),token=requests.start('creators');token.wanted='rank=growth';assert.equal(requests.get('creators').wanted,'rank=growth');
 const result=withDeadline(()=>new Promise(()=>{}),token.controller,1000);requests.cancel('creators');await assert.rejects(result,/取消/);
});
test('点回已显示的榜单会提交导航并清除旧报错，不再请求',async()=>{
 const {readFileSync}=require('node:fs');
 const vm=require('node:vm');
 const initial='https://bht.example/?updates_page=3';
 const location={href:initial};
 const state={};
 const pushes=[];
 const history={
  replaceState(value){this.state=value;},
  pushState(value,_,url){this.state=value;location.href=url.href;pushes.push(url.href);},
 };
 const nodes={
  '[data-status-text]':{},
  '[data-section-retry]':{hidden:true},
  '[data-section-fallback]':{hidden:true},
 };
 const panel={
  dataset:{publicSection:'creators'},
  classList:{toggle(name,value){state[name]=value;}},
  querySelector(selector){return nodes[selector];},
  setAttribute(name,value){state[name]=value;},
  removeAttribute(name){delete state[name];},
 };
 const detail={href:'https://bht.example/view/creator/1'};
 const hiddenRank={name:'rank'};
 const handlers={},requests=[];
 const document={
  getElementById:id=>id==='creators'?panel:null,
  querySelectorAll:selector=>({
   '[data-section-fallback]':[nodes['[data-section-fallback]']],
   'a[data-public-detail]':[detail],
   '#creators input[type=hidden]':[hiddenRank],
  })[selector]||[],
  addEventListener(type,fn){handlers[type]=fn;},
 };
 const fetch=(url,{signal})=>new Promise(resolve=>requests.push({url,signal,resolve}));
 vm.runInNewContext(readFileSync(require.resolve('./assets/navigation.js'),'utf8'),{
  window:{fetch,AbortController,addEventListener(){}},document,history,location,URL,fetch,
  AbortController,setTimeout,clearTimeout,scrollX:0,scrollY:0,
 });
 function click(rank){
  const link={href:'/?rank='+rank,dataset:{publicParam:'rank'},hasAttribute:()=>false};
  handlers.click({target:{closest:selector=>selector==='a[data-public-param]'?link:null},button:0,preventDefault(){}});
 }
 const flush=()=>new Promise(resolve=>setImmediate(resolve));
 click('growth');await flush();
 assert.equal(requests.length,1);
 assert.equal(requests[0].url.searchParams.get('rank'),'growth');
 requests[0].resolve(new Response('failure',{status:503}));await flush();
 assert.match(nodes['[data-status-text]'].textContent,/加载失败/);
 assert.equal(nodes['[data-section-retry]'].hidden,false);
 click('popular');await flush();
 const url=new URL(location.href);
 assert.equal(url.searchParams.has('rank'),false);
 assert.equal(url.searchParams.get('updates_page'),'3');
 assert.equal(pushes.length,2);
 assert.equal(requests.length,1);
 assert.equal(nodes['[data-status-text]'].textContent,'');
 assert.equal(nodes['[data-section-retry]'].hidden,true);
 assert.equal(nodes['[data-section-fallback]'].hidden,true);
 assert.equal(state['section-failed'],false);
 assert.equal(hiddenRank.value,'popular');
 assert.equal(new URL(detail.href).searchParams.get('from'),'/?updates_page=3#creators');
 // 正在加载时也应取消已经放弃的请求，迟到的失败不能污染现有榜单。
 click('growth');await flush();
 try{
  assert.equal(requests.length,2);
  click('popular');await flush();
  assert.equal(requests.length,2);
  assert.equal(requests[1].signal.aborted,true);
  assert.equal(state['aria-busy'],undefined);
 }finally{requests[1]?.resolve(new Response('late failure',{status:503}));await flush();}
 assert.equal(nodes['[data-status-text]'].textContent,'');
});
