import {test} from 'node:test';
import assert from 'node:assert/strict';
import {setImmediate as flush} from 'node:timers/promises';
import {initFollowSearch} from './follow-search.js';

function setup() {
  class Element extends EventTarget {
    children=[];dataset={};value='';
    append(...children){this.children.push(...children);}
    replaceChildren(){this.children=[];}
    querySelectorAll(){return this.children.map(row=>row.children[1]);}
  }
  const elements=new Map(),$=id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);};
  const calls=[],added=[];
  const search=initFollowSearch({document:{getElementById:$,createElement:()=>new Element()},
    api:(url,{signal})=>new Promise(resolve=>calls.push({url,signal,resolve})),
    add:async(kind,id)=>{added.push({kind,id});return {id};}});
  const send=(id,event)=>$(id).dispatchEvent(new Event(event,{cancelable:true}));
  return {search,$,send,calls,added,submit(value){$('follow-search-input').value=value;send('follow-search-input','input');send('follow-search-form','submit');}};
}

test('添加关注不自动读全库；只提交非空搜索，保留关键词翻页，显式关注',async()=>{
  const x=setup();x.search.setAvailable({server:'https://server.example',busy:false});x.search.open('creator');
  x.submit('   ');assert.equal(x.calls.length,0);
  x.submit('  创作者  ');
  assert.equal(x.calls[0].url,'/api/remote/search?kind=creator&q=%E5%88%9B%E4%BD%9C%E8%80%85&page=1');
  x.calls[0].resolve({page:1,limit:1,total:2,items:[{id:'123',name:'结果'}]});await flush();
  assert.equal(x.added.length,0);
  x.send('follow-search-next','click');
  assert.match(x.calls[1].url,/page=2$/);
  x.calls[1].resolve({page:2,limit:1,total:2,items:[{id:'456',name:'另一个'}]});await flush();
  const button=x.$('follow-search-results').children[0].children[1];
  button.dispatchEvent(new Event('click'));await flush();
  assert.deepEqual(x.added,[{kind:'creator',id:'456'}]);
  assert.equal(button.textContent,'已关注');assert.equal(button.disabled,true);
  x.search.close();
});

test('关闭、修改关键词或切换服务器后，旧搜索不能覆盖当前结果',async()=>{
  const x=setup();x.search.setAvailable({server:'https://one.example',busy:false});x.search.open('creator');
  x.submit('第一个');x.submit('第二个');
  assert.equal(x.calls[0].signal.aborted,true);
  x.calls[0].resolve({page:1,limit:1,total:1,items:[{id:'1'}]});await flush();
  assert.equal(x.$('follow-search-results').children.length,0);
  x.search.setAvailable({server:'https://two.example',busy:false});
  assert.equal(x.calls[1].signal.aborted,true);
  x.search.close();x.search.open('video');x.submit('视频');
  x.calls[1].resolve({page:1,limit:1,total:1,items:[{id:'2'}]});
  x.calls[2].resolve({page:1,limit:1,total:1,items:[{id:'BV17x411w7KC',name:'视频',followed:true}]});
  await flush();
  assert.match(x.calls[2].url,/kind=video/);
  assert.equal(x.$('follow-search-results').children[0].children[1].disabled,true);
  x.search.close();
});
