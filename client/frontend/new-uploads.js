// new-uploads.js 按 UP 展示本地候选，展开时独立分页视频；复用库的横排资料与图片加载。
// 展开状态在轮询时保留，查询/离开/关闭后的旧请求不能覆盖当前视图。见 docs/client-new-uploads.md。
import {publishedAt} from './view.mjs';
import {renderEntityRow} from './cards.js';
import {initImages} from './images.js';

export function initNewUploads({api,notify}) {
  const $=id=>document.getElementById(id),images=initImages({api});
  const node=(tag,text,cls)=>{const el=document.createElement(tag);if(text!=null)el.textContent=text;if(cls)el.className=cls;return el;};
  const states=new Map(),working=new Set(),childLimit=5;
  let usable=false,visible=false,loading=false,sequence=0,viewVersion=0,page=1,q='',sort='published',timer,readError='',scopeKey='',emptyNode;
  let result={items:[],total:0,video_total:0,page:1,limit:20,coverage:{}},configured=false;
  function controls(){
    $('uploads-loading').hidden=!loading;
    $('uploads-check').disabled=!usable||!configured||result.busy||!result.config?.new_uploads?.enabled;
    $('uploads-previous').disabled=!usable||loading||page<=1;
    $('uploads-next').disabled=!usable||loading||page*result.limit>=result.total;
    $('uploads-sort').disabled=!usable;
    $('uploads-rows').setAttribute('aria-busy',String(loading));
    for(const state of states.values()){
      state.toggle.disabled=!usable;
      state.previous.disabled=!usable||state.loading||state.page<=1;
      state.next.disabled=!usable||state.loading||state.page*childLimit>=state.total;
      state.retry.disabled=!usable||state.loading;
      for(const button of state.rows.querySelectorAll('button[data-video-id]'))button.disabled=!usable||working.has(button.dataset.videoId);
    }
  }
  function status(){
    const c=result.coverage||{},cfg=result.config?.new_uploads;
    $('uploads-counts').textContent=`${c.creators||0} 位 UP · 检查有效 ${c.fresh||0} · 待首次检查 ${c.unchecked||0} · 已过期 ${c.stale||0} · 查询异常 ${c.failed||0}`;
    $('uploads-range').textContent=cfg?`本地关注 UP · 最近 ${cfg.lookback_days} 天 · 每位 UP 每 ${cfg.check_interval_hours} 小时检查`:'本地关注 UP';
    const cooldown=c.cooldown_until>Date.now()?`下次重试不早于 ${new Date(c.cooldown_until).toLocaleString('zh-CN')}。`:'';
    $('uploads-state').textContent=readError||result.config_error||result.runtime_error||(!configured?'配置 B站 Cookie 后后台将检查新投稿。':!cfg?.enabled?'新投稿检查已关闭，可继续浏览本地结果。':`${result.busy?'后台正在分批检查。':'按 UP 展示最近一次已发现的结果，展开查看视频。'} ${cooldown}`);
    $('uploads-config-path').textContent=result.config_path||'后台启动后生成配置文件';
    $('uploads-oldest').textContent=c.oldest_completed_at?`最旧完整检查：${new Date(c.oldest_completed_at).toLocaleString('zh-CN')}；候选数量不代表 B站实时总量。`:'完整检查尚未开始或仍在补查。';
    $('uploads-sort-note').textContent=sort==='count'?'按剩余新内容数量排序，关注后 UP 的位置可能变化。':sort==='popular'?'按本地已有粉丝数从高到低排序，未知粉丝数排在最后。':sort==='title'?'按 UP 名称排序，同名以 UID 区分。':'按 UP 已发现的最新投稿排序，关注视频不改变排序时间。';
  }
  function resetGroups(){viewVersion++;for(const state of states.values()){state.request++;state.root.remove();}states.clear();scopeKey='';}
  function invalidateChildren(){for(const state of states.values()){state.request++;state.loading=false;state.note.textContent='';state.panel.setAttribute('aria-busy','false');}}
  async function follow(v,button){
    if(!usable||working.has(v.id))return;working.add(v.id);button.disabled=true;button.textContent='关注中…';
    try{const f=await api(`/api/new-uploads/${encodeURIComponent(v.id)}/follow`,{method:'POST',body:'{}'});notify(f.pending_submission?'已保存本地关注，后台将继续确认。':'已保存本地关注。');}
    catch(error){notify(error.message,true);}
    finally{working.delete(v.id);invalidateChildren();await load();}
  }
  function renderVideos(state){
    const fragment=document.createDocumentFragment();
    for(const v of state.items){
      const button=node('button',working.has(v.id)?'关注中…':'关注','button primary');button.type='button';button.dataset.videoId=v.id;button.disabled=!usable||working.has(v.id);button.addEventListener('click',()=>follow(v,button));
      const item={id:v.id,name:v.title,cover:v.cover,published_at:v.published_at,metric:v.views};
      fragment.append(renderEntityRow({item,kind:'video',images,actions:[button]}));
    }
    if(!state.items.length)fragment.append(node('p','当前范围暂无匹配的未关注视频。','uploads-empty'));
    state.rows.replaceChildren(fragment);
    const start=state.total?(state.page-1)*childLimit+1:0,end=Math.min(state.page*childLimit,state.total);
    state.range.textContent=`${start}–${end} / 共 ${state.total} 条`;
  }
  async function loadVideos(state){
    if(!usable||!visible||!state.open)return;
    const request=++state.request,version=viewVersion;state.loading=true;state.error.textContent='';state.retry.hidden=true;state.note.textContent='正在读取视频…';state.panel.setAttribute('aria-busy','true');controls();
    try{
      const data=await api(`/api/new-uploads/creators/${encodeURIComponent(state.id)}/videos?page=${state.page}&limit=${childLimit}&q=${encodeURIComponent(q)}`);
      if(version!==viewVersion||request!==state.request||!visible||!usable||!state.open||states.get(state.id)!==state)return;
      state.items=data.items;state.total=data.total;state.page=data.page;renderVideos(state);state.note.textContent='';
    }catch(error){if(version===viewVersion&&request===state.request&&visible&&state.open){state.error.textContent=error.message;state.retry.hidden=false;state.note.textContent='';}}
    finally{if(version===viewVersion&&request===state.request){state.loading=false;state.panel.setAttribute('aria-busy','false');controls();}}
  }
  function toggle(state){
    if(!usable)return;state.open=!state.open;state.panel.hidden=!state.open;state.toggle.setAttribute('aria-expanded',String(state.open));state.toggle.textContent=`${state.count} 条${q?'匹配':''}新内容 ${state.open?'⌃':'⌄'}`;
    if(state.open){if(!state.items.length)state.note.textContent='正在读取视频…';void loadVideos(state);}else{state.request++;state.loading=false;state.panel.setAttribute('aria-busy','false');}
    controls();
  }
  function newGroup(group){
    const id=group.item.id,root=node('article',null,'uploads-group'),header=node('div',null,'uploads-group-header'),panel=node('section',null,'uploads-group-panel');
    root.dataset.creatorId=id;panel.id=`uploads-videos-${id}`;panel.hidden=true;panel.setAttribute('aria-label',`${group.item.name||id} 的新投稿`);
    const toggleButton=node('button',null,'uploads-toggle');toggleButton.type='button';toggleButton.setAttribute('aria-expanded','false');toggleButton.setAttribute('aria-controls',panel.id);
    const state={id,root,header,panel,toggle:toggleButton,open:false,items:[],total:group.new_count,count:group.new_count,page:1,request:0,loading:false,stamp:''};
    state.note=node('p',null,'uploads-child-note');state.error=node('p',null,'follow-error');state.retry=node('button','重试','text-button');state.retry.type='button';state.retry.hidden=true;state.retry.addEventListener('click',()=>loadVideos(state));
    state.rows=node('div',null,'uploads-video-rows');const footer=node('div',null,'uploads-child-footer');state.range=node('span');state.previous=node('button','上一组','button secondary small');state.next=node('button','查看更多','button secondary small');state.previous.type=state.next.type='button';
    state.previous.addEventListener('click',()=>{state.page--;void loadVideos(state);});state.next.addEventListener('click',()=>{state.page++;void loadVideos(state);});footer.append(state.range,state.previous,state.next);
    toggleButton.addEventListener('click',()=>toggle(state));header.addEventListener('click',event=>{if(!event.target.closest('a,button')&&!window.getSelection()?.toString())toggle(state);});
    panel.append(state.note,state.error,state.retry,state.rows,footer);root.append(header,panel);return state;
  }
  function render(){
    const key=`${q}|${sort}|${result.config?.new_uploads?.lookback_days}`;
    if(scopeKey&&scopeKey!==key)resetGroups();scopeKey=key;
    const active=new Set(result.items.map(group=>group.item.id));
    for(const [id,state]of states)if(!active.has(id)){state.request++;state.root.remove();states.delete(id);}
    const container=$('uploads-rows');emptyNode?.remove();emptyNode=null;
    for(const [index,group] of result.items.entries()){
      let state=states.get(group.item.id);if(!state){state=newGroup(group);states.set(state.id,state);}
      const stamp=JSON.stringify(group);
      if(state.stamp!==stamp){
        state.stamp=stamp;state.count=group.new_count;const info=renderEntityRow({item:group.item,kind:'creator',images});
        info.querySelector('.entity-row-info').append(node('p',`最新投稿 ${publishedAt(group.latest_published_at)}`,'uploads-latest'));
        state.toggle.textContent=`${state.count} 条${q?'匹配':''}新内容 ${state.open?'⌃':'⌄'}`;state.toggle.setAttribute('aria-label',`展开或收起 ${group.item.name||state.id} 的新投稿`);state.header.replaceChildren(info,state.toggle);
      }
      if(container.children[index]!==state.root)container.insertBefore(state.root,container.children[index]||null);
      if(state.open&&!state.loading)void loadVideos(state);
    }
    if(!result.items.length){emptyNode=node('p',result.coverage.creators===0?'先在 UP 主库关注创作者。':result.coverage.unchecked||result.coverage.stale?'暂无已发现候选，部分 UP 尚待完整检查。':'当前范围暂无有未关注新内容的 UP。','uploads-empty');container.replaceChildren(emptyNode);}
    $('uploads-page').textContent=`${result.total} 位 UP · 已发现未关注 ${result.video_total} 条 · 第 ${page} 页`;
    status();controls();
  }
  async function load(){
    if(!usable||!visible)return;
    const current=++sequence;loading=true;controls();
    try{const data=await api(`/api/new-uploads/creators?page=${page}&q=${encodeURIComponent(q)}&sort=${encodeURIComponent(sort)}`);if(current!==sequence||!visible||!usable)return;readError='';result=data.catalog;page=result.page;configured=data.configured;render();}
    catch(error){if(current===sequence&&visible){readError=error.message;status();notify(error.message,true);}}
    finally{if(current===sequence){loading=false;controls();}}
  }
  function polling(){clearInterval(timer);if(visible&&usable)timer=setInterval(()=>{if(!loading)void load();},15000);}
  $('uploads-search').addEventListener('submit',event=>{event.preventDefault();q=$('uploads-query').value.trim();page=1;resetGroups();void load();});
  $('uploads-sort').value=sort;
  $('uploads-sort').addEventListener('change',()=>{sort=$('uploads-sort').value;page=1;resetGroups();void load();});
  $('uploads-previous').addEventListener('click',()=>{page--;resetGroups();void load();});
  $('uploads-next').addEventListener('click',()=>{page++;resetGroups();void load();});
  $('uploads-check').addEventListener('click',async()=>{try{await api('/api/new-uploads/check',{method:'POST',body:'{}'});notify('已请求检查到期 UP，后台将按预算分批执行。');await load();}catch(error){notify(error.message,true);}});
  return {
    show(){visible=true;polling();return load();},
    leave(){visible=false;sequence++;loading=false;resetGroups();polling();},
    setConnected(value){const changed=usable!==value;usable=value;if(changed){if(!usable){sequence++;loading=false;viewVersion++;invalidateChildren();}polling();if(visible&&usable)void load();}controls();}
  };
}
