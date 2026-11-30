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
