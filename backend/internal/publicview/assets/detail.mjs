// 公开只读详情：纯展示复用Agent模块，已有资料/指标/版本API分开读取。
// Go嵌入时只将下面固定相对导入改为同一资源包目录，见 details.go 和 docs/public-details.md。
import {compactNumber,publishedAt,snapshotChanges} from '../../../../client/frontend/view.mjs';
import {renderTrend,selectTrend,renderSamples} from '../../../../client/frontend/trend.mjs';

export function imageURL(value){
  try{const u=new URL(String(value).startsWith('//')?'https:'+value:value);if(u.username||u.password||u.port||!['http:','https:'].includes(u.protocol)||!['hdslb.com','biliimg.com'].some(host=>u.hostname===host||u.hostname.endsWith('.'+host)))return '';u.protocol='https:';return u.href;}catch{return '';}
}
export async function readJSON(url,{signal,timeout=8000,fetcher=fetch}={}){
  const controller=new AbortController();let timer,abort;
  const deadline=new Promise((resolve,reject)=>{
    abort=()=>{controller.abort();reject(new Error('请求已取消。'));};signal?.addEventListener('abort',abort,{once:true});if(signal?.aborted)abort();
    timer=setTimeout(()=>{reject(new Error('读取超时，请重试。'));controller.abort();},timeout);
  });
  const work=async()=>{const response=await fetcher(url,{method:'GET',headers:{Accept:'application/json'},credentials:'same-origin',cache:'no-store',signal:controller.signal});
    if(!response.ok||!(response.headers.get('Content-Type')||'').includes('application/json'))throw new Error('暂时无法读取，请重试。');
    const data=await response.json();if(data.ok===false){const e=new Error(data.code==='RATE_LIMITED'?'访问较频繁，请稍后重试。':data.code==='DETAIL_NOT_RECORDED'?'服务器尚未保存完整资料。':data.code==='SNAPSHOT_NOT_FOUND'?'没有该版本快照。':'暂时无法读取，请重试。');e.code=data.code;throw e;}return data;};
  try{return await Promise.race([Promise.resolve().then(work),deadline]);}finally{clearTimeout(timer);signal?.removeEventListener('abort',abort);}
}

if(typeof document!=='undefined'&&document.querySelector('[data-detail-kind]')){
 const root=document.querySelector('[data-detail-kind]'),kind=root.dataset.detailKind,id=root.dataset.detailId,creator=kind==='creator',base=`/api/detail/${kind}/${encodeURIComponent(id)}`;
 const $=name=>document.getElementById('detail-'+name),message=(part,text,error=false)=>{const el=document.getElementById(part+'-message');el.textContent=text;el.classList.toggle('error',error);};
 const node=(tag,text,cls)=>{const el=document.createElement(tag);if(text!=null)el.textContent=text;if(cls)el.className=cls;return el;};
 const date=at=>at>0?new Date(at).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai'}):'暂无记录';
 const active=new Map(),cache=new Map();let shownDays='30',metrics=null,versions=[],nextBefore=0,selected=0,selectedSnapshot=null,width=0;
 let interrupted=[];
 async function run(part,work){
  active.get(part)?.controller.abort();const token={controller:new AbortController(),restart:()=>run(part,work)};active.set(part,token);
  const valid=()=>active.get(part)===token,read=url=>readJSON(url,{signal:token.controller.signal});
  try{await work(read,valid);}catch(e){if(valid())message(part,e.message,true);}finally{if(valid()){active.delete(part);root.querySelectorAll(`[data-retry="${part}"]`).forEach(b=>b.disabled=false);if(part==='versions')$('older').disabled=false;if(part==='snapshot')$('compare').disabled=!selectedSnapshot||selected<=1;}}
 }
 function saved(){message('saved','正在读取已保存资料…');root.querySelector('[data-retry=saved]').disabled=true;return run('saved',async(read,valid)=>{
  let d;try{d=await read(base+'/saved');}catch(e){if(valid()&&e.code==='DETAIL_NOT_RECORDED'){message('saved','服务器尚未保存完整资料。');$('description').textContent='已有内容会在成功采集后显示。';$('observed').textContent='暂无完整资料记录';return;}throw e;}
  if(!valid())return;const item=d.item||{};$('name').textContent=item.name||id;document.title=`${item.name||id} · ${creator?'UP 主':'视频'}记录`;
  $('identity').textContent=`${creator?'UID ':''}${id}${!creator&&item.published_at?' · 投稿 '+publishedAt(item.published_at):''}`;$('observed').textContent=`服务器最后记录 v${item.seq} · ${date(item.observed_at)}`;$('metric').textContent=compactNumber(item.metric);
  $('metric').title=item.metric?.toLocaleString('zh-CN')||'未知';
  if(!creator){
   $('comments').textContent=compactNumber(item.comment_count);
   $('comments').title=item.comment_count?.toLocaleString('zh-CN')||'未知';
  }
  $('description').textContent=d.description||'暂无简介。';
  const avatar=$('avatar');avatar.replaceChildren(node('span',(item.name||id).slice(0,1)));avatar.classList.toggle('video',!creator);const url=imageURL(item.cover);if(url){const img=node('img');img.alt='';img.referrerPolicy='no-referrer';img.addEventListener('error',()=>img.remove(),{once:true});img.src=url;avatar.append(img);}
  if(!creator&&item.owner_id){const a=$('owner');a.hidden=false;a.textContent='UP 主：'+(item.owner_name||item.owner_id);const target=new URL(`/view/creator/${encodeURIComponent(item.owner_id)}`,location.origin);const from=new URL(location.href).searchParams.get('from');if(from)target.searchParams.set('from',from);a.href=target.href;}message('saved','');
 });}
 function draw(chartOnly=false){
  const series=selectTrend(kind,metrics,$('series')?.value);
  const title=series.label+'变化';
  const model=renderTrend($('chart'),series.points,title);
  if(chartOnly)return;
  $('chart-title').textContent=title;
  $('series-note').textContent=`${model.points.length} 个真实 UTC 日采样，缺失日期保留为空。${series.truncated?'已达服务器采样上限。':''}`;
  renderSamples($('samples'),model.points);
 }
 function history(days=$('days').value){message('history','正在读取历史指标…');root.querySelector('[data-retry=history]').disabled=true;return run('history',async(read,valid)=>{
  let d;try{d=await read(base+'?days='+days);}catch(e){if(valid())$('days').value=shownDays;throw e;}if(!valid())return;
  shownDays=days;metrics=d.metrics;draw();message('history',d.record?.recorded?'':'服务器暂无完整观测记录，缺失指标保留为空。');
 });}
 function renderVersions(){const fragment=document.createDocumentFragment();for(const entry of versions){const button=node('button');button.type='button';button.dataset.seq=entry.seq;button.setAttribute('aria-pressed',String(entry.seq===selected));button.append(node('strong',`v${entry.seq} · ${entry.seq===1?'首次记录':'内容更新'}`),node('time',date(entry.at)));button.addEventListener('click',()=>snapshot(entry.seq));fragment.append(button);}if(!versions.length)fragment.append(node('p','尚无可查看的内容版本。','note'));$('versions').replaceChildren(fragment);$('older').hidden=!nextBefore;}
 function loadVersions(before=0){message('versions',before?'正在读取更早版本…':'正在读取最近版本…');root.querySelector('[data-retry=versions]').disabled=true;$('older').disabled=true;return run('versions',async(read,valid)=>{
  const d=await read(base+'/versions'+(before?'?before='+before:''));if(!valid())return;
  const items=Array.isArray(d.items)?d.items:[];versions=before?[...versions,...items.filter(v=>!versions.some(old=>old.seq===v.seq))]:items;nextBefore=d.has_more?d.next_before:0;renderVersions();message('versions','');
 });}
 async function getSnapshot(read,seq){if(cache.has(seq))return cache.get(seq);const d=await read(base+'/snapshot?seq='+seq);cache.set(seq,d.snapshot);if(cache.size>4)cache.delete(cache.keys().next().value);return d.snapshot;}
 function raw(){if($('raw').open)$('snapshot').textContent=selectedSnapshot?JSON.stringify(selectedSnapshot,null,2):'先选择一个版本。';}
 function snapshot(seq,compare=false){message('snapshot',compare?'正在读取上一版本…':'正在读取所选版本…');$('compare').disabled=true;return run('snapshot',async(read,valid)=>{
  const after=await getSnapshot(read,seq);let before=null;if(compare&&seq>1)before=await getSnapshot(read,seq-1);if(!valid())return;
  selected=seq;selectedSnapshot=after;renderVersions();$('snapshot-title').textContent=`v${seq} 的内容${compare?'变化':''}`;const fragment=document.createDocumentFragment();
  const changes=snapshotChanges(kind,before,after);for(const change of changes){const row=node('article',null,'content-change');row.append(node('h3',change.label));if(compare){const old=node('div',null,'before-value');old.append(node('span','之前'),node('pre',change.before||'（空）'));row.append(old);}const next=node('div',null,'after-value');next.append(node('span',compare?'之后':'保存内容'),node('pre',change.after||'（空）'));row.append(next);fragment.append(row);}$('changes').replaceChildren(fragment);$('snapshot').textContent='';raw();message('snapshot',compare?(changes.length?`与 v${seq-1} 比较，${changes.length} 项稳定内容变化。`:'稳定内容字段没有变化。'):seq>1?`已读取 v${seq}；点击比较后才读取 v${seq-1}。`:'首次记录作为后续对比基线。');
 });}
 root.querySelectorAll('[data-retry]').forEach(button=>button.addEventListener('click',()=>({saved,history:()=>history(),versions:()=>loadVersions()})[button.dataset.retry]()));
 $('series')?.addEventListener('change',()=>draw());
 $('days').addEventListener('change',()=>history());$('older').addEventListener('click',()=>loadVersions(nextBefore));$('compare').addEventListener('click',()=>snapshot(selected,true));$('raw').addEventListener('toggle',raw);
 if(typeof ResizeObserver!=='undefined')new ResizeObserver(()=>{const next=$('chart').clientWidth;if(next&&next!==width){width=next;draw(true);}}).observe($('chart'));
 // BFCache 保留加载中的界面，只恢复离开时尚未完成的读取及其原参数。
 window.addEventListener('pagehide',event=>{
  const pending=[...active.values()];active.clear();
  interrupted=event.persisted?pending.map(token=>token.restart):[];
  for(const token of pending)token.controller.abort();
 });
 window.addEventListener('pageshow',event=>{
  const pending=interrupted;interrupted=[];
  if(event.persisted)for(const restart of pending)restart();
 });
 saved();history();loadVersions();
}
