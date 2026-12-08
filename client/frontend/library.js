// library.js 编排公开总览、本地库/公开搜索、自动关注与设置；业务请求经本地Agent，图片直连白名单CDN。
import {routeForHash,cardPageLimits} from './view.mjs';
import {renderCards} from './cards.js';
import {initDetail} from './detail.js';
import {initImages} from './images.js';
import {initFollowSearch} from './follow-search.js';

export function initLibrary({api,notify,onScan,navigate}) {
  const $ = id => document.getElementById(id);
  const images=initImages({api});
  const views = {creator:{page:1,q:'',pending:false,sort:'published'},video:{page:1,q:'',pending:false,sort:'published'}};
  let usable=false,agentOnline=false,ready=false,busy=false,server='',kind='creator',current='overview',result={items:[],page:1,total:0,limit:20};
  let lastLocalLoad=0;
  const summaryJobs=new Map(),summaryReads=new Map(),summaryNotes=new Map();
  let summaryEpoch=0;
  let loadSequence=0,overviewSequence=0,dashboard=null,loadedOverview=false,lastRefresh=0;
  let dialogKind='creator',currentRoute=routeForHash(location.hash);
  const number = value => value == null ? '未知' : Number(value).toLocaleString('zh-CN');
  const date = value => value ? new Date(value).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai'}) : '尚无观测';
  const path = f => `/api/follows/${f.kind}/${encodeURIComponent(f.id)}`;
  const post = url => api(url,{method:'POST',body:'{}'});
  function node(tag,text,className) {const el=document.createElement(tag);if(text!=null)el.textContent=text;if(className)el.className=className;return el;}
  function button(text,action,className='button secondary') {const el=node('button',text,className);el.type='button';el.disabled=!usable||busy;el.addEventListener('click',()=>run(action));return el;}
  function serverState(text,error=false) {$('server-status').textContent=text;$('server-status').className=`connection-status${error?' offline':''}`;}
  const followSearch=initFollowSearch({api,add:(k,id)=>run(()=>add(k,id))});
  function controls() {
    for(const id of ['library-panel','server-form','directory-form','follow-form','overview-panel'])for(const el of $(id).querySelectorAll('input,button,select'))el.disabled=!usable||busy;
    $('library-previous').disabled=!usable||busy||result.page<=1;
    $('library-next').disabled=!usable||busy||result.page*result.limit>=result.total;
    $('test-server').disabled=!usable||busy||!server;
    $('refresh-library').disabled=!usable||busy||!server||!result.items.length;
    $('retry-pending').disabled=!usable||busy||!server||!dashboard?.pending;
    $('overview-refresh').disabled=!usable||busy||!server;
    followSearch.setAvailable({server:usable?server:'',busy});
  }
  function counts(value) {
    const oldPending=dashboard?.pending;dashboard=value;server=value.server_url;images.setSource(server);
    const publicLink=$('overview-public-link');publicLink.hidden=!server;if(server)publicLink.href=server+'/';else publicLink.removeAttribute('href');
    $('creator-library-count').textContent=value.creators;$('video-library-count').textContent=value.videos;
    $('local-creators').textContent=value.creators;$('local-videos').textContent=value.videos;$('local-pending').textContent=value.pending;
    controls();return oldPending!==undefined&&oldPending!==value.pending;
  }
  async function localDashboard() {const data=await api('/api/overview');counts(data);return data;}
  function renderOverview(value) {
    const data=value.public;
    for(const [field,id] of [['creators','public-creators'],['videos','public-videos']])$(id).textContent=data?number(data.summary[field]):'—';
    $('overview-time').textContent=data?`上次读取 ${date(data.fetched_at)}`:'尚未读取';
    loadedOverview=true;
  }
  async function refreshOverview() {
    const sequence=++overviewSequence;
    try {const data=await post('/api/overview/refresh?summary=1');if(sequence!==overviewSequence)return;counts(data);renderOverview(data);$('overview-error').hidden=true;serverState('服务器已连接');lastRefresh=Date.now();}
    catch(error) {if(sequence!==overviewSequence)return;$('overview-error').textContent=`${error.message} 已保留最近读取的数据，个人关注可继续使用。`;$('overview-error').className='inline-notice error';$('overview-error').hidden=false;serverState('服务器暂不可达',true);}
  }
  function context() {
    const state=views[kind],creator=kind==='creator';
    $('library-title').textContent=creator?'我的 UP 主库':'我的视频库';
    $('library-query').placeholder=creator?'筛选已关注的名称、UID 或空间链接':'筛选已关注的标题、BV 号或视频链接';
    $('library-sort').value=state.sort;
    $('library-sort').querySelector('[value="popular"]').textContent=creator?'粉丝数':'播放量';
    $('library-sort').querySelector('[value="views"]').hidden=!creator;
    $('pending-filter').checked=state.pending;
    $('library-source').textContent='个人关注保存在本机';
    if(state.sort==='hot')$('library-source').textContent+=' · 最近热门按近7日观测增量，缺少采样的排在末尾';
    if(creator&&state.sort==='views')$('library-source').textContent+=' · 播放量为本地已关注视频的播放合计';
    $('refresh-library').textContent='↻ 刷新库资料';
    summaryNote();
  }
  function summaryKey(base,k){const view=views[k];return base+'|'+summaryEpoch+'|'+k+'|'+view.page+'|'+view.q+'|'+view.sort+'|'+view.pending;}
  function summaryNote(){const text=summaryNotes.get(summaryKey(server,kind))||'';$('library-read-note').textContent=text;$('library-read-note').hidden=!text;}
  function syncLocalSummaries(requestedKind,base,force=false,requestedIDs=null){
    if(base!==server)return Promise.resolve(null);
    const noteKey=summaryKey(base,requestedKind),ids=requestedIDs||result.items.map(item=>item.id),key=noteKey+'|'+[...ids].sort().join(','),epoch=summaryEpoch;
    if(!ids.length)return Promise.resolve(null);
    if(summaryJobs.has(key))return summaryJobs.get(key);
    if(!force&&Date.now()-(summaryReads.get(key)||0)<60000)return Promise.resolve(null);
    summaryReads.set(key,Date.now());summaryNotes.set(noteKey,'正在更新本地资料与历史变化…');summaryNote();
    const job=(async()=>{
      try{if(!ids.length)return null;let data=null;for(let i=0;i<ids.length;i+=24){const chunk=ids.slice(i,i+24);const params=new URLSearchParams({kind:requestedKind});for(const id of chunk)params.append('id',id);data=await post('/api/follows/refresh?'+params);}summaryNotes.delete(noteKey);await localDashboard();return data;}
      catch(error){summaryNotes.set(noteKey,'资料更新未完成，已保留可用资料与本地关注。'+error.message);throw error;}
      finally{summaryJobs.delete(key);summaryNote();if(epoch===summaryEpoch&&server===base&&kind===requestedKind&&current===(kind==='creator'?'creators':'videos')&&!$('follow-rows').querySelector('details[open]'))await load(false);}
    })();
    summaryJobs.set(key,job);return job;
  }
  function renderRows(data) {renderCards({container:$('follow-rows'),data,kind,button,images,onRefresh:async f=>{await api('/api/library/'+f.kind+'/'+encodeURIComponent(f.id)+'?days=30&page=1');await load();},onRetry:async f=>{await submit(f);await reload();},onRemove:async f=>{await api(path(f),{method:'DELETE',body:'{}'});await reload();notify('已取消本地关注，服务器公共采集和历史保留。');},onScan});}
  async function load(sync=true) {
    if(!usable)return;
    const state=views[kind],requestedKind=kind,sequence=++loadSequence;
    if(current===(requestedKind==='creator'?'creators':'videos')){const hash=`#${current}`;history.replaceState(null,'',location.pathname+location.search+hash);currentRoute=routeForHash(hash);}
    context();$('library-loading').hidden=false;
    const query=new URLSearchParams({kind:requestedKind,q:state.q,page:String(state.page),sort:state.sort});
    query.set('limit',String(cardPageLimits[size]||20));
    if(state.pending)query.set('pending','1');
    try {
      const data=await api('/api/follows?'+query);
      if(sequence!==loadSequence)return;
      result=data;state.page=data.page;renderRows(data);lastLocalLoad=Date.now();
      $('library-page').textContent=`第 ${data.page} / ${Math.max(1,Math.ceil(data.total/data.limit))} 页 · 共 ${data.total} 项`;
      if(sync)void syncLocalSummaries(requestedKind,server).catch(()=>{});
    }catch(error) {
      if(sequence!==loadSequence)return;
      result={items:[],page:1,limit:20,total:0};$('library-page').textContent='未能读取';
      const empty=node('div',null,'empty-copy');empty.append(node('p',error.message),button('前往设置',()=>navigate('settings')));$('follow-rows').replaceChildren(empty);
    }finally{if(sequence===loadSequence){$('library-loading').hidden=true;controls();}}
  }
  async function reload() {await localDashboard();if(current==='creators'||current==='videos')await load();}
  async function run(action) {
    if(!usable||busy)return;busy=true;controls();
    try{return await action();}catch(error){notify(error.message,true);await reload().catch(()=>{});}
    finally{busy=false;controls();}
  }
  async function submit(f) {
    await post(`${path(f)}/submit`);
    await post(`${path(f)}/refresh`).catch(error=>notify(`提交已确认，读取资料暂未完成：${error.message}`,true));
  }
  async function add(followKind,id) {
    const f=await api('/api/follows',{method:'POST',body:JSON.stringify({kind:followKind,id})});
    notify(f.remote?.tracking_state==='paused'||f.remote?.status==='paused'?'已保存本地关注，服务器已暂停此目标。':f.needs_attention?`已保存本地关注，需要手动核对。${f.last_error||''}`:f.pending_submission?`已保存本地关注，服务器尚未确认；后台将重试。${f.last_error||''}`:'已关注，服务器已确认持续跟踪。',Boolean(f.pending_submission));
    if(!f.pending_submission)await post(`${path(f)}/refresh`).catch(error=>notify(`已关注并提交，资料暂未读取：${error.message}`,true));
    summaryReads.clear();await reload();return f;
  }
  async function settings() {
    const data=await api('/api/settings');$('data-directory').value=data.data_directory;$('directory-current').textContent=data.data_directory;
    $('directory-bytes').textContent=`${(data.state_bytes/1024).toLocaleString('zh-CN',{maximumFractionDigits:1})} KB`;
    const cfg=await api('/api/interactions').catch(()=>null);
    if(cfg){$('interactions-enabled').checked=cfg.enabled;$('interactions-like').checked=cfg.sources.includes('like');$('interactions-coin').checked=cfg.sources.includes('coin');$('interactions-favorite').checked=cfg.sources.includes('favorite');$('interactions-interval').value=String(cfg.interval_minutes);$('interactions-max').value=String(cfg.max_auto_follow);$('interactions-badge').textContent=cfg.enabled?'已开启':'未开启';}
  }
  $('interactions-form').addEventListener('submit',event=>{event.preventDefault();run(async()=>{
    const sources=[];for(const [id,name] of [['interactions-like','like'],['interactions-coin','coin'],['interactions-favorite','favorite']])if($(id).checked)sources.push(name);
    const cfg={enabled:$('interactions-enabled').checked,sources,interval_minutes:Number($('interactions-interval').value),max_auto_follow:Number($('interactions-max').value)};
    await api('/api/interactions',{method:'PUT',body:JSON.stringify(cfg)});notify('互动自动关注设置已保存。');await settings();
  });});
  $('interactions-run').addEventListener('click',()=>run(async()=>{await api('/api/interactions/run',{method:'POST',body:'{}'});notify('已执行一轮互动检查。');}));
  $('server-form').addEventListener('submit',event=>{event.preventDefault();run(async()=>{
    const data=await api('/api/remote/connection',{method:'PUT',body:JSON.stringify({server_url:$('server-url').value.trim()})});
    server=data.server_url;summaryEpoch++;summaryReads.clear();summaryNotes.clear();$('server-url').value=server;$('server-note').textContent=server?`已保存 ${server}，待提交关注会自动申请跟踪。`:'未配置服务器，本地关注仍可保存。';
    overviewSequence++;lastRefresh=0;const overview=await localDashboard();renderOverview(overview);$('overview-error').hidden=true;
    serverState(server?'服务器已配置':'服务器未配置');notify('服务器配置已保存。');if(server)await refreshOverview();
  });});
  $('test-server').addEventListener('click',()=>run(async()=>{await post('/api/remote/test');serverState('服务器已连接');notify('服务器连接成功。');}));
  $('directory-form').addEventListener('submit',event=>{event.preventDefault();run(async()=>{
    if(!confirm('将现有关注、配置、扫描状态和受保护Cookie复制到新目录，并保留原目录备份。确认切换？'))return;
    await api('/api/settings/directory',{method:'PUT',body:JSON.stringify({data_directory:$('data-directory').value.trim()})});await settings();notify('工作目录已切换，重启后继续使用新位置，原数据已保留。');
  });});
  $('open-follow-dialog').addEventListener('click',()=>{dialogKind=kind;$('follow-dialog-title').textContent=kind==='creator'?'添加 UP 关注':'添加视频关注';$('follow-input-label').textContent=kind==='creator'?'UP 主 UID / 空间链接':'视频 BV 号 / 视频链接';$('follow-input').placeholder=kind==='creator'?'例如 600428973':'例如 BV17x411w7KC';$('follow-input').value='';followSearch.open(kind);$('follow-dialog').showModal();$('follow-input').focus();});
  $('follow-dialog').addEventListener('close',followSearch.close);
  $('follow-dialog-close').addEventListener('click',()=>$('follow-dialog').close());
  $('follow-form').addEventListener('submit',event=>{event.preventDefault();run(async()=>{await add(dialogKind,$('follow-input').value.trim());$('follow-dialog').close();});});
  $('library-search').addEventListener('submit',event=>{event.preventDefault();run(async()=>{views[kind].q=$('library-query').value.trim();views[kind].page=1;await load();});});
  $('library-sort').addEventListener('change',()=>run(async()=>{views[kind].sort=$('library-sort').value;views[kind].page=1;await load();}));
  $('pending-filter').addEventListener('change',()=>run(async()=>{views[kind].pending=$('pending-filter').checked;views[kind].page=1;await load();}));
  $('library-previous').addEventListener('click',()=>run(async()=>{views[kind].page--;await load();}));
  $('library-next').addEventListener('click',()=>run(async()=>{views[kind].page++;await load();}));
  $('refresh-library').addEventListener('click',()=>run(async()=>{
    await syncLocalSummaries(kind,server,true);await reload();notify('服务器已记录的库资料已刷新。');
  }));
  $('retry-pending').addEventListener('click',()=>run(async()=>{
    const pending=await api('/api/follows?pending=1');let confirmed=0;
    for(const f of pending.items.slice(0,5)){try{await submit(f);confirmed++;}catch{}}
    await reload();notify(`已确认 ${confirmed} 项；其余待提交项由后台继续重试。`);
  }));
  $('overview-refresh').addEventListener('click',()=>run(refreshOverview));
  const detail=initDetail({api,notify,onAdd:add,onChanged:localDashboard,onScan,onSyncSummaries:(k,ids)=>syncLocalSummaries(k,server,false,ids),images});
  let size='standard';try{const saved=localStorage.getItem('bht.card-size');if(['compact','standard','large'].includes(saved))size=saved;}catch{}
  function applyDensity(value){
    size=value;$('card-size').value=value;$('follow-rows').dataset.size=value;
    if((current==='creators'||current==='videos')){views[kind].page=1;void load();}
  }
  $('card-size').value=size;$('follow-rows').dataset.size=size;
  $('card-size').addEventListener('change',()=>{applyDensity($('card-size').value);try{localStorage.setItem('bht.card-size',size);}catch{}window.dispatchEvent(new CustomEvent('bht-density',{detail:size}));});
  window.addEventListener('bht-density',event=>{if(event.detail!==size)applyDensity(event.detail);});
  controls();
  return {
    setConnected(value){agentOnline=value;usable=value&&ready;detail.setConnected(usable);controls();},
    async connect(){ready=false;usable=false;detail.setConnected(false);controls();const data=await api('/api/remote/connection');server=data.server_url;$('server-url').value=server;$('server-note').textContent=server?`当前服务器：${server}`:'未配置服务器，本地关注仍可保存。';serverState(server?'服务器已配置':'服务器未配置');const overview=await localDashboard();renderOverview(overview);await settings();ready=true;usable=agentOnline;detail.setConnected(usable);controls();await this.show(current,currentRoute);},
    async show(view,route=routeForHash(location.hash)){current=view;currentRoute=route;if(view==='detail'){await detail.show(route);return;}detail.leave();if(!usable)return;if(view==='creators'||view==='videos'){kind=view==='creators'?'creator':'video';$('library-query').value=views[kind].q;await load();}else if(view==='overview'){const data=await localDashboard();renderOverview(data);if(server&&Date.now()-lastRefresh>60000)await refreshOverview();}else if(view==='settings')await settings();},
    async tick(){if(!usable||busy)return;if(current==='detail')await detail.tick();const data=await api('/api/overview');const changed=counts(data);if(current==='overview'&&!loadedOverview)renderOverview(data);if((changed||Date.now()-lastLocalLoad>8000)&&(current==='creators'||current==='videos')&&!$('follow-dialog').open&&document.activeElement?.tagName!=='INPUT')await load();},
    add(followKind,id){return run(()=>add(followKind,id));}
  };
}
