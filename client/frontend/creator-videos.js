// creator-videos.js 在 UP 详情内展示投稿，支持扫描、批量关注、逐条下载和本地回放。
// 所有排序在 Agent 对完整已获取集合应用，未完成扫描持续显示部分结果。见 docs/client-catalog.md。
// 批量仅确认成功后移除卡片，失败项保留并可随本页重试。见 docs/client-batch-follow.md。
import {renderCards} from './cards.js';
import {quickDownload} from './downloads.js';
import {stateLabel} from './view.mjs';

export function initCreatorVideos({api,notify,onAdd,onChanged,onSyncSummaries,images}) {
  const $=id=>document.getElementById(id);
  let uid='',connected=false,working=false,loading=false,sequence=0,lastRead=0,stamp='',scope='followed',sort='published',q='',page=1;
  let result={items:[],page:1,total:0,limit:20},job=null,configured=false,elsewhere=false;
  let view=0,progress='',followErrors=new Map();
  const downloads=new Map(),visibleDownloads=new Map();
  let submissionVersion=0;
  const running=()=>job?.state==='running'||job?.state==='cancelling';
  function controls(){
    const disabled=!connected||working;
    for(const el of $('creator-videos-panel').querySelectorAll('button,input,select'))el.disabled=disabled||el.dataset.submitting==='true';
    $('creator-videos-follow-page').disabled=disabled||loading||scope!=='discovered'||!result.items.some(item=>!item.followed);
    $('creator-videos-previous').disabled=disabled||loading||result.page<=1;
    $('creator-videos-next').disabled=disabled||loading||result.page*result.limit>=result.total;
    $('creator-scan-start').disabled=disabled||!configured||running()||elsewhere;
    $('creator-scan-resume').hidden=!job?.can_resume;
    $('creator-scan-resume').disabled=disabled||!configured||elsewhere;
    $('creator-scan-cancel').hidden=!running();
    $('creator-scan-cancel').disabled=disabled||job?.state==='cancelling';
    $('creator-scan-settings').hidden=configured;
  }
  async function act(work){
    if(!connected||working)return;
    const owner=uid;working=true;controls();
    try{await work();await onChanged();}catch(error){notify(error.message,true);}
    finally{working=false;controls();}
    if(uid===owner)await load(true);
  }
  function button(text,action,className='button secondary'){
    const el=document.createElement('button');el.type='button';el.textContent=text;el.className=className;el.disabled=!connected||working;
    el.addEventListener('click',()=>act(action));return el;
  }
  // 与关注操作分开。下载只锁住当前 BV，翻页和轮询重绘后继续显示它的入队结果。
  function downloadAction(id,name){
    const button=document.createElement('button'),link=document.createElement('a'),error=document.createElement('small');
    button.type='button';button.className='card-download';button.title='按下载设置加入队列';
    link.className='card-queued';
    error.className='card-download-error';error.setAttribute('role','alert');
    function paint(){
      const state=downloads.get(id);
      const label=state?.local?'✓ 已下载':state?.queued;
      button.hidden=Boolean(label);
      button.dataset.submitting=String(Boolean(state?.pending));
      button.disabled=!connected||working||Boolean(state?.pending);
      button.textContent=state?.pending?'加入中…':state?.error?'重试下载':'↓ 下载';
      button.setAttribute('aria-label',button.textContent+' '+(name||id));
      link.hidden=!label;link.textContent=label||'';
      link.href=state?.local?'#local/'+id:'#downloads';
      link.title=state?.local?'打开本地回放':state?.volatile?'仅保存在 Agent 内存中，点击查看下载队列':'查看下载队列';
      link.setAttribute('aria-label',[label,name||id,link.title].join(' '));
      error.textContent=state?.error||'';error.hidden=!state?.error;
    }
    visibleDownloads.set(id,paint);paint();
    button.addEventListener('click',async()=>{
      if(!connected||working||!uid||button.hidden||downloads.get(id)?.pending)return;
      const pending={pending:true};
      downloads.set(id,pending);paint();
      try{
        const data=await quickDownload(api,id);
        if(downloads.get(id)!==pending)return;
        downloads.set(id,{version:++submissionVersion,volatile:data.volatile,queued:data.stage||(data.existing?(data.status==='已暂停'?'已暂停':'已在队列'):'✓ 已加入')});
      }catch(e){
        if(downloads.get(id)!==pending)return;
        downloads.set(id,{queued:e.uncertain?'结果待确认':'',error:e.message||'未能加入下载队列'});
      }
      visibleDownloads.get(id)?.();
    });
    return {button,link,error};
  }
  function render(data,force){
    result=data.catalog;page=result.page;job=data.job;configured=data.configured;elsewhere=Boolean(data.busy_elsewhere);
    $('creator-videos-followed').setAttribute('aria-pressed',String(scope==='followed'));
    $('creator-videos-discovered').setAttribute('aria-pressed',String(scope==='discovered'));
    $('creator-videos-count').textContent=`${scope==='followed'?'已关注':'未关注'} ${result.total} 个视频`;
    $('creator-videos-page').textContent=`第 ${page} / ${Math.max(1,Math.ceil(result.total/result.limit))} 页 · 共 ${result.total} 项`;
    const note=job?`${stateLabel(job.state)} · 已获取 ${job.count} / ${job.total??'未知'} 个可见投稿 · ${job.message}`:(elsewhere?'另一个 UP 的扫描正在进行，可在投稿发现中查看。':'获取这位 UP 的可见投稿，选择感兴趣的视频关注。');
    $('creator-scan-note').textContent=note+(scope==='discovered'?' · 此处只显示尚未本地关注的结果。':'');
    const pending=scope==='discovered'?result.items.filter(item=>!item.followed):[];
    const followPage=$('creator-videos-follow-page');
    followPage.hidden=scope!=='discovered';
    followPage.textContent=progress||`关注本页（${pending.length}）`;
    if(sort==='hot')$('creator-scan-note').textContent+=' 最近热门使用近7日观测增量；新发现投稿暂无历史采样。';
    const nextStamp=JSON.stringify([scope,result.items]);
    if(force||stamp!==nextStamp){
      stamp=nextStamp;visibleDownloads.clear();
      renderCards({container:$('creator-videos-rows'),data:result,kind:'video',publicMode:scope==='discovered',button,images,resolveImages:false,followErrors,downloadAction,
        onAdd:(kind,id)=>onAdd(kind,id),
        onRefresh:f=>api(`/api/current/video/${f.id}?refresh=1`),
        onRetry:f=>api(`/api/follows/video/${f.id}/submit`,{method:'POST',body:'{}'}),
        onRemove:f=>api(`/api/follows/video/${f.id}`,{method:'DELETE',body:'{}'})});
    }
    controls();
  }
  async function load(force=false){
    if(!uid||!connected)return;
    const token=++sequence,owner=uid,version=submissionVersion;loading=true;controls();$('creator-videos-loading').hidden=false;
    try{
      const data=await api(`/api/creator-videos/${owner}?`+new URLSearchParams({scope,sort,q,page:String(page),limit:String(pageLimits[$('creator-videos-size').value]||20)}));
      if(token!==sequence||owner!==uid)return;
      // 列表本身没变时也要更新按钮。已发布的本地视频优先于迟到的入队应答。
      const saved=new Set(data.downloaded);
      for(const {id} of data.catalog.items){
        const previous=downloads.get(id),stage=data.download_stages?.[id];
        if(saved.has(id))downloads.set(id,{local:true});
        else if(previous?.version>version)continue;
        else if(stage)downloads.set(id,{queued:stage.stage||stage.status,volatile:stage.volatile,error:stage.message});
        else if(previous?.local||data.download_stages&&previous?.queued)downloads.delete(id);
        else continue;
        visibleDownloads.get(id)?.();
      }
      render(data,force);$('creator-videos-error').hidden=true;lastRead=Date.now();
    }catch(error){if(token===sequence){$('creator-videos-error').textContent=error.message+' 已保留上次读取的结果。';$('creator-videos-error').hidden=false;}}
    finally{if(token===sequence){loading=false;$('creator-videos-loading').hidden=true;controls();}}
  }
  async function start(resume=false){
    const owner=uid;
    await act(async()=>{
      await api('/api/scan',{method:'POST',body:JSON.stringify({creator_id:owner,resume})});
      if(uid===owner){scope='discovered';page=1;q='';$('creator-videos-query').value='';}
    });
  }
  // 固定本次页内ID；每批最多10项，ignored尾项继续，已处理失败项留给下一次显式点击。
  async function followPage(){
    if(!connected||working||loading||scope!=='discovered')return;
    const pending=[...new Set(result.items.filter(item=>!item.followed).map(item=>item.id))];
    if(!pending.length)return;
    const owner=uid,token=view,queue=[...pending];working=true;
    let done=0;
    const current=()=>uid===owner&&view===token&&connected;
    try{
      while(queue.length&&current()){
        const ids=queue.splice(0,10);
        progress=`关注中 ${done}/${pending.length}`;
        $('creator-videos-follow-page').textContent=progress;controls();
        const succeeded=new Set();
        try{
          const data=await api('/api/follows/batch',{method:'POST',body:JSON.stringify({ids,creator_id:owner})});
          if(!current())break;
          const entries=data?.results;
          if(!Array.isArray(entries)||entries.length!==ids.length||entries.some((item,i)=>!item||item.id!==ids[i]||typeof item.ok!=='boolean'||item.ignored&&item.ok)||entries.every(item=>item.ignored))throw Error('批量应答不完整，请重试。');
          const ignored=[];
          for(const item of entries){
            if(item.ignored){ignored.push(item.id);continue;}
            done++;
            if(item.ok){succeeded.add(item.id);followErrors.delete(item.id);}
            else followErrors.set(item.id,item.error||'服务器未确认跟踪，请重试。');
          }
          queue.unshift(...ignored);
        }catch(error){
          if(!current())break;
          done+=ids.length;
          for(const id of ids)followErrors.set(id,error.message);
        }
        if(!current())break;
        result={...result,items:result.items.filter(item=>!succeeded.has(item.id)),total:Math.max(0,result.total-succeeded.size)};
        progress=`关注中 ${done}/${pending.length}`;
        render({catalog:result,job,configured,busy_elsewhere:elsewhere},true);
      }
      if(current()){
        try{await onChanged();}catch(error){if(current()){$('creator-videos-error').textContent=error.message;$('creator-videos-error').hidden=false;}}
        if(current())await load(true);
      }
    }finally{
      working=false;progress='';
      if(uid)render({catalog:result,job,configured,busy_elsewhere:elsewhere},true);
      controls();
    }
  }
  for(const value of ['followed','discovered'])$('creator-videos-'+value).addEventListener('click',()=>{scope=value;page=1;load(true);});
  $('creator-videos-sort').addEventListener('change',()=>{sort=$('creator-videos-sort').value;page=1;load(true);});
  $('creator-videos-search').addEventListener('submit',event=>{event.preventDefault();q=$('creator-videos-query').value.trim();page=1;load(true);});
  for(const [name,delta] of [['previous',-1],['next',1]])$('creator-videos-'+name).addEventListener('click',()=>{page+=delta;load(true);});
  $('creator-scan-start').addEventListener('click',()=>start());$('creator-scan-resume').addEventListener('click',()=>start(true));
  $('creator-scan-cancel').addEventListener('click',()=>act(()=>api('/api/scan/cancel',{method:'POST',body:'{}'})));
  $('creator-videos-follow-page').addEventListener('click',followPage);
  const pageLimits={compact:30,standard:20,large:12};
  function density(value){$('creator-videos-size').value=value;$('creator-videos-rows').dataset.size=value;if(uid&&connected){page=1;load(true);}}
  let size='standard';try{const saved=localStorage.getItem('bht.card-size');if(['compact','standard','large'].includes(saved))size=saved;}catch{}density(size);
  $('creator-videos-size').addEventListener('change',()=>{const value=$('creator-videos-size').value;density(value);try{localStorage.setItem('bht.card-size',value);}catch{}window.dispatchEvent(new CustomEvent('bht-density',{detail:value}));});
  window.addEventListener('bht-density',event=>density(event.detail));
  return {
    setConnected(value){connected=value;controls();},
    show(id){sequence++;view++;downloads.clear();visibleDownloads.clear();followErrors=new Map();progress='';uid=id||'';scope='followed';sort='published';q='';page=1;stamp='';job=null;result={items:[],page:1,total:0,limit:20};$('creator-videos-panel').hidden=!uid;$('creator-videos-rows').replaceChildren();$('creator-videos-query').value='';$('creator-videos-sort').value=sort;$('creator-videos-error').hidden=true;controls();if(uid)load(true);},
    leave(){sequence++;view++;downloads.clear();visibleDownloads.clear();uid='';loading=false;$('creator-videos-loading').hidden=true;},
    start,
    tick(){if(uid&&connected&&!working&&!loading&&Date.now()-lastRead>2000&&!$('creator-videos-rows').querySelector('details[open]'))return load();}
  };
}
