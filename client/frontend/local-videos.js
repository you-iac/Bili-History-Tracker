// 本地视频和独立回放页。只读已登记的归档，更新投稿由用户显式提交到下载队列。
// 接口与本地文件边界见 docs/client-local-download.md。
import {safeImageURL} from './images.js';
import {publishedAt} from './view.mjs';
import {duration,mountPlayer} from './local-player.js';

const $=key=>document.getElementById('lv-'+key);
const el=(tag,cls='',text='')=>Object.assign(document.createElement(tag),{className:cls,textContent:text});
const time=n=>n?new Date(n*1000).toLocaleString('zh-CN',{hour12:false}):'—';
function button(text,click,cls='lv-link'){
  return Object.assign(el('button',cls,text),{type:'button',onclick:click});
}
function link(text,url,cls){
  return Object.assign(el('a',cls,text),{href:url});
}
function image(box,raw){
  const src=safeImageURL(raw);
  if(!src)return;
  const img=el('img');
  img.referrerPolicy='no-referrer';
  img.alt='';img.loading='lazy';img.decoding='async';
  img.onerror=()=>img.remove();
  img.src=src;
  box.append(img);
}
function avatar(name,src){
  const box=el('span','lv-avatar',Array.from(name||'?')[0]);
  image(box,src);
  return box;
}
export function cardState(item){
  if(item.Unavailable)return '目录不可用';
  if(item.Videos)return duration(item.Duration);
  if(item.UnavailableVideos)return '视频不可用';
  return [item.Comments&&'评论',item.Danmaku&&'弹幕',item.Subtitles&&'字幕'].filter(Boolean).join(' · ')||'暂无视频';
}
function card(item,small=false){
  const a=link('','#local/'+item.BV,small?'lv-mini':'lv-card');
  const cover=el('div','lv-cover'),info=el('div','lv-info');
  cover.append(el('span','lv-fallback','▷'));
  image(cover,item.Pic);
  cover.append(el('span','lv-duration',cardState(item)));
  if(item.Videos>1&&!small)cover.append(el('span','lv-count',item.Videos+' 个分 P'));
  const title=el('strong','',item.Title||item.BV);
  title.title=item.Title||item.BV;
  info.append(title,el('small','',item.Creator||item.BV));
  if(!small)info.append(el('small','lv-date','更新于 '+publishedAt(item.Updated)));
  if(item.UnavailableVideos&&item.Videos)info.append(el('div','lv-warning',item.UnavailableVideos+' 个分 P 不可用'));
  a.append(cover,info);
  return a;
}

export function initLocalVideos(api,custom){
  const grid=$('grid'),watch=$('watch'),query=$('query'),message=$('message');
  let active=false,route={},version=0,page=1,release,timer;
  const post=path=>api(path,{method:'POST',body:'{}'});
  async function list(){
    const token=++version;
    grid.replaceChildren();
    const params=new URLSearchParams({view:'cards',q:query.value.trim(),page});
    message.textContent='正在读取本地视频…';
    $('pages').replaceChildren();
    try{
      const data=await api('/api/archives?'+params);
      if(version!==token)return;
      page=data.Page;
      $('total').textContent=data.Total;
      grid.replaceChildren(...data.Items.map(item=>card(item)));
      message.textContent='';
      if(!data.Total){
        message.textContent=query.value.trim()?'没有匹配的本地视频。':'还没有保存的投稿。';
        if(!query.value.trim())message.append(link('去下载','#downloads','lv-link'));
      }
      if(data.Total>24){
        const change=delta=>{page+=delta;void list();window.scrollTo(0,0);};
        const prev=button('上一页',()=>change(-1),'button secondary');
        const next=button('下一页',()=>change(1),'button secondary');
        prev.disabled=page===1;next.disabled=page*24>=data.Total;
        $('pages').append(prev,page+' / '+Math.ceil(data.Total/24),next);
      }
    }catch(e){
      if(token===version){grid.replaceChildren();$('total').textContent='';message.textContent=e.message;}
    }
  }
  query.oninput=()=>{
    page=1;version++;clearTimeout(timer);timer=setTimeout(list,180);
  };
  $('scan').onclick=async()=>{
    clearTimeout(timer);
    const token=++version;
    $('scan').disabled=true;
    message.textContent='正在校验本地文件…';
    try{
      const data=await post('/api/archives/scan');
      if(token!==version)return;
      page=1;query.value='';
      const next=version+1;
      await list();
      if(version===next&&data.skipped?.length)message.textContent='已跳过冲突或不完整目录 '+data.skipped.join('、');
    }catch(e){if(token===version)message.textContent=e.message;}
    finally{$('scan').disabled=false;}
  };
  async function open(bv){
    const token=++version,base='/api/archives/'+bv;
    watch.textContent='正在读取本地投稿…';
    try{
      const m=await api(base);
      if(token!==version)return;
      release=renderWatch(watch,m,api,base,()=>custom(bv),()=>post(base+'/open'),async()=>{
        await post(base+'/organize');
        if(token===version){release?.();release=null;await open(bv);}
      });
    }catch(e){
      if(token===version)watch.textContent='无法打开该投稿。请检查文件位置或返回本地视频重新扫描。 '+e.message;
    }
  }
  function update(){
    version++;clearTimeout(timer);
    release?.();release=null;watch.replaceChildren();
    if(!active)return;
    if(route.view==='local')void list();
    if(route.view==='watch')void open(route.id);
  }
  return {
    show(next){route=next;update();},
    connect(value){if(active!==value){active=value;update();}}
  };
}

function renderWatch(host,m,api,base,update,openFolder,organize){
  const info=m.Info,owner=info.Owner||{},updated=m.Updated;
  const parts=Object.entries(m.Parts).sort(([,a],[,b])=>a.Page-b.Page);
  const last=Math.max(0,...Object.values(updated));
  host.innerHTML=`
    <header class="lv-heading"><h1></h1><div></div></header>
    <section class="lv-owner"><div><strong></strong><small></small></div></section>
    <section class="lv-main">
      <div class="lv-player card"></div>
      <div class="lv-about"><div class="lv-actions"></div><p></p></div>
    </section>
    <aside class="lv-side">
      <section class="lv-chapters card"></section>
      <section class="lv-dm card"></section>
      <section class="lv-related"></section>
    </aside>
    <section class="lv-comments card" aria-label="本地评论"></section>`;
  const find=selector=>host.querySelector(selector);
  find('h1').textContent=info.Title||m.BV;
  find('.lv-heading div').textContent=[m.BV,info.Pubdate&&'发布于 '+time(info.Pubdate),last&&'本地更新于 '+time(last)].filter(Boolean).join('   ·   ');
  find('.lv-owner').prepend(avatar(owner.Name,owner.Face));
  find('.lv-owner strong').textContent=owner.Name||'作者未知';
  find('.lv-owner small').textContent=owner.Mid?'UID '+owner.Mid:'UP 主';
  const actions=find('.lv-actions'),source=el('span','lv-source');
  const status=el('span','lv-warning');
  actions.append(source,button('更新投稿',update,'button primary'),button('打开目录',async()=>{
    try{await openFolder();status.textContent='';}catch(e){status.textContent=e.message;}
  },'button secondary'));
  if(Object.values(m.Parts).some(p=>/^(video|P\d{3,}(-\d+)?)\.mp4$/.test(p.File))){
    const rename=button('整理文件名',async()=>{
      rename.disabled=true;
      try{await organize();}catch(e){status.textContent=e.message;rename.disabled=false;}
    },'button secondary');
    rename.title='将旧视频和对应字幕改为标题和 BV 号命名，不重新下载';
    actions.append(rename);
  }
  actions.after(status);
  const desc=find('.lv-about p');
  desc.textContent=info.Desc||'';
  if(!info.Desc)desc.hidden=true;
  if(info.Desc?.length>160||info.Desc?.split('\n').length>3){
    desc.classList.add('lv-collapsed');
    const more=button('展开简介',()=>{more.textContent=desc.classList.toggle('lv-collapsed')?'展开简介':'收起简介';});
    desc.after(more);
  }
  const player=find('.lv-player'),side=find('.lv-dm'),chapter=find('.lv-chapters');
  let dispose;
  function choose(cid,p){
    dispose?.();
    chapter.querySelectorAll('button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.cid===cid)));
    const tracks=m.Subtitles?.[cid]||[];
    const stamps=[tracks.length>0&&tracks.length+' 条字幕',p.File&&(p.Height?p.Height+'p':'本地视频'),updated['视频'+cid]&&'视频 '+publishedAt(updated['视频'+cid]),updated['弹幕'+cid]&&'弹幕 '+publishedAt(updated['弹幕'+cid])];
    source.textContent=stamps.filter(Boolean).join(' · ')||'本地记录';
    dispose=mountPlayer({api,base,cid,part:p,unavailable:m.UnavailableMedia?.[cid],host:player,side,tracks});
  }
  chapter.hidden=parts.length<=1;
  if(parts.length>1){
    const list=el('div','lv-parts');
    chapter.append(el('h2','','视频选集 · '+parts.length),list);
    for(const [cid,p] of parts){
      const b=button('',()=>choose(cid,p),'lv-part');
      b.dataset.cid=cid;
      b.append(el('span','','P'+p.Page+'  '+p.Part),el('small','',p.File?duration(p.Duration):m.UnavailableMedia?.[cid]?'视频不可用':'无视频'));
      list.append(b);
    }
  }
  if(parts.length)choose(...(parts.find(([,p])=>p.File)||parts[0]));
  else{
    player.hidden=true;side.hidden=true;source.textContent='仅保存互动记录';
  }
  const related=find('.lv-related');
  api('/api/archives?view=cards').then(data=>{
    if(!related.isConnected)return;
    const items=data.Items.filter(x=>x.BV!==m.BV&&!x.Unavailable).slice(0,5);
    if(items.length)related.append(el('h2','','更多本地视频'),...items.map(x=>card(x,true)));
  }).catch(()=>{related.hidden=true;});
  comments(find('.lv-comments'),api,base,m);
  return ()=>dispose?.();
}

// 站内热度只决定采集范围。本地排序依据已保存的点赞数和时间。
export function threadURL(base,filter,order,page,root=''){
  if(root)return base+'/replies/'+encodeURIComponent(root)+'?threads=1&page='+page;
  if(filter==='changes')return base+'/changes?page='+page;
  const q=new URLSearchParams({threads:'1',page,order});
  if(filter!=='all'){q.set('filter',filter);q.set('all','1');}
  return base+'/comments?'+q;
}
function postBody(x,sub=false){
  const post=el('article',sub?'lv-post lv-sub':'lv-post'),body=el('div','lv-body');
  const name=x.Name||(x.UID&&x.UID!=='0'?'UID '+x.UID:'匿名用户');
  const user=el('div','lv-user');
  user.append(el('strong','',name));
  if(x.UP)user.append(el('span','lv-up','UP'));
  if(x.Pinned)user.append(el('span','lv-pin','置顶'));
  if(x.Status!=='正常')user.append(el('span','lv-gone',x.Status));
  if(!sub&&x.Root!=='0')user.append(el('span','lv-pin','楼中楼'));
  const text=el('div','lv-text',x.Text);
  body.append(user,text);
  if(x.Images?.length){
    const album=el('div','lv-album');
    for(const src of x.Images)image(album,src);
    body.append(album);
  }
  const meta=el('div','lv-meta');
  const likes=el('span','lv-likes');
  likes.innerHTML='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round" aria-hidden="true"><path d="M3 10h4v11H3zM7 11l5-9c4 0 2 5 2 7h6c2 0 2 2 1 5l-2 7H7"/></svg>';
  likes.append(String(x.Likes));
  likes.title='本地记录的点赞数';
  const delta=x.Likes-x.Prev;
  meta.append(el('time','',time(x.Time)),likes);
  if(delta)meta.append(el('span','lv-delta',(delta>0?'+':'')+delta));
  if(x.UpLiked)meta.append(el('span','lv-heart','♥ UP 主觉得很赞'));
  if(x.Since)meta.append(el('span','','首次未见 '+time(x.Since)));
  body.append(meta);
  post.append(avatar(name,x.Face),body);
  return post;
}

function thread(x,api,base){
  const post=postBody(x);
  if(x.Root!=='0')return post;
  const body=post.querySelector('.lv-body'),n=x.LocalReplies||0;
  if(!n){
    if(x.Replies)body.append(el('small','lv-hint','平台共 '+x.Replies+' 条回复，本地未保存'));
    return post;
  }
  const sub=el('div','lv-thread'),actions=el('div','lv-reply-actions'),note=el('small','lv-hint');
  const preview=x.Preview||[];
  let seq=0;
  const total='本地 '+n+' 条回复'+(x.Replies>n?' · 平台 '+x.Replies+' 条':'');
  function compact(){
    seq++;
    sub.replaceChildren(...preview.map(r=>postBody(r,true)));
    actions.replaceChildren(el('span','',total));
    if(n>preview.length)actions.append(button('查看全部 ›',()=>load(1)));
    note.textContent='';
  }
  async function load(page){
    const id=++seq;note.textContent='正在读取…';
    try{
      const data=await api(threadURL(base,'','',page,x.ID));
      if(id!==seq||!post.isConnected)return;
      if(page===1)sub.replaceChildren();
      sub.append(...data.Items.map(r=>postBody(r,true)));
      actions.replaceChildren(el('span','',total));
      if(data.More)actions.append(button('更多回复',()=>load(page+1)));
      actions.append(button('收起回复',compact));
      note.textContent='';
    }catch(e){if(seq===id)note.textContent=e.message;}
  }
  compact();body.append(sub,actions,note);
  return post;
}

function comments(host,api,base,m){
  host.innerHTML=`
    <div class="lv-discussion">
      <h2>评论 <span></span></h2>
      <div class="lv-order"><button data-order="likes">最热</button><button data-order="time">最新</button><button data-order="original">原始顺序</button></div>
      <select aria-label="筛选评论"><option value="all">全部评论</option><option value="new">本次新增</option><option value="missing">消失或删除</option><option value="changes">变化记录</option></select>
    </div>
    <div class="lv-scope"><span></span><button class="lv-link">导出全部评论</button></div>
    <div class="lv-feed"></div><div class="lv-more" role="status"></div>`;
  const find=s=>host.querySelector(s);
  const feed=find('.lv-feed'),more=find('.lv-more'),filter=find('select'),count=find('h2 span');
  const orders=host.querySelectorAll('[data-order]'),save=find('.lv-scope button');
  let order='likes',seq=0;
  find('.lv-scope span').textContent=[m.CommentScope||'本地记录',m.Updated['评论']&&'更新于 '+time(m.Updated['评论'])].filter(Boolean).join(' · ');
  async function load(page=1){
    const id=++seq,changes=filter.value==='changes';
    if(page===1){feed.replaceChildren();count.textContent='';}
    for(const b of orders){
      b.setAttribute('aria-pressed',String(b.dataset.order===order));
      b.disabled=changes;
    }
    more.textContent='正在读取…';
    try{
      const data=await api(threadURL(base,filter.value,order,page));
      if(id!==seq||!host.isConnected)return;
      const rows=changes?data:data.Items;
      if(!changes){
        count.textContent=data.Total;
        count.title=filter.value==='all'?'本地主评论数':'当前筛选结果数';
      }
      for(const x of rows){
        if(changes){
          const row=el('div','lv-event');
          row.append(el('time','',time(x.At)),el('b','',x.Kind),(x.Scope==='评论'?'评论':'弹幕')+' #'+x.ID);
          if(x.Old)row.append(el('p','','原文　'+x.Old));
          feed.append(row);
        }else feed.append(filter.value==='all'?thread(x,api,base):postBody(x));
      }
      more.replaceChildren();
      if(changes?rows.length===50:data.More)more.append(button('加载更多',()=>load(page+1)));
      else if(!feed.childElementCount)more.textContent=filter.value==='all'?'还没有本地评论，可通过「更新投稿」补充。':'此范围暂无记录';
      else more.textContent='已显示全部本地记录';
    }catch(e){
      if(id===seq)more.replaceChildren(e.message,button('重试',()=>load(page)));
    }
  }
  filter.onchange=()=>load();
  for(const b of orders)b.onclick=()=>{order=b.dataset.order;void load();};
  save.onclick=async()=>{
    save.disabled=true;
    const lines=[];
    try{
      for(let page=1;host.isConnected;page++){
        const rows=await api(base+'/comments?all=1&page='+page);
        if(!host.isConnected)return;
        for(const row of rows)lines.push(JSON.stringify(row)+'\n');
        if(rows.length<50)break;
      }
      const a=el('a');
      a.download=m.BV+'.jsonl';a.href=URL.createObjectURL(new Blob(lines));a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),5000);
    }catch(e){more.textContent=e.message;}
    finally{save.disabled=false;}
  };
  void load();
}
