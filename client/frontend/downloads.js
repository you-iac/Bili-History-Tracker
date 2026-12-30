// 下载队列、详情快捷操作和共用设置弹窗，回放由 local-videos.js 接管。
import {routeForHash} from './view.mjs';
const $=key=>document.getElementById('dl-'+key);
const node=(tag,text='',cls='')=>Object.assign(document.createElement(tag),{textContent:text,className:cls});
const date=n=>n?new Date(n*1000).toLocaleString('zh-CN'):'—';
function run(work){return event=>{event?.preventDefault();Promise.resolve().then(work).catch(e=>$('note').textContent=e.message);};}
function button(title,work){const b=node('button',title,'button secondary');b.type='button';b.onclick=run(work);return b;}
function check(parent,title,on=true){const label=node('label'),box=node('input');box.type='checkbox';box.checked=on;label.append(box,title);parent.append(label);return box;}
// 详情和视频库复用同一个下载设置窗口。默认下载由 Agent 读取文件，网页不缓存偏好。
const replyNames={none:'仅主楼',preview:'随附回复',page:'每楼首屏',all:'每楼全部回复'};
const canStop=(mode,range)=>mode!=='full'&&['count','all'].includes(range);
function commentScope(v){
  const priority=v.roots_first?'主楼优先':'';
  if(v.comment_mode==='full')return ['完整核对',priority].filter(Boolean).join(' · ');
  const range={count:'前 '+v.hot_limit+' 条',percent:'前 '+v.percent+'%',all:'全部符合条件',page:'仅首页'};
  const filter={with:'仅有回复',without:'仅无回复'};
  const mode=v.reply_filter==='without'?'none':v.reply_mode;
  return [(v.comment_mode==='hot'?'热门':'最新')+'主评论'+range[v.limit_mode||'count'],
    v.min_likes?'≥ '+v.min_likes+' 赞':'',filter[v.reply_filter],replyNames[mode],
    ['page','all'].includes(mode)?priority:'',
    v.smart_stop&&canStop(v.comment_mode,v.limit_mode)?'连续 '+v.empty_page_limit+' 页无新增匹配即停':''].filter(Boolean).join(' · ');
}
const scopes={active:['等待中','运行中'],attention:['已暂停','失败','部分完成'],done:['完成']};
const controls={'等待中':['top','pause','cancel'],'运行中':['pause','cancel'],'已暂停':['resume','cancel'],'完成':[]};
const actionTitles={top:'置顶',pause:'暂停',cancel:'取消',resume:'继续',retry:'重试'};

export function downloadSummary(v){
  const parts=[];
  if(v.video)parts.push('视频 ≤ '+v.height+'p');
  if(v.video||v.danmaku||v.subtitles)parts.push(v.parts==='first'?'仅 P1':'全部分 P');
  if(v.comments)parts.push(commentScope(v));
  if(v.danmaku)parts.push('弹幕');
  if(v.subtitles)parts.push('字幕 · '+({all:'全部语言',zh:'仅中文'}[v.subtitle_options?.languages]||v.subtitle_options?.languages||'全部语言'));
  return parts.join('  ·  ');
}

export function taskScope(t){
  if(!t.Comments)return '';
  if(t.Rule)return commentScope(t.Rule);
  if(t.HotLimit)return '热门前 '+t.HotLimit+' 条';
  return t.Full?'完整核对':'最新一页';
}

function initSettings(api,write,afterSave){
  const dialog=$('dialog'),form=$('settings'),choices=$('options').querySelector('div');
  let custom=null,request=0,saving=false;
  const close=()=>{if(!saving)dialog.close();};
  $('close').onclick=$('cancel').onclick=close;
  dialog.oncancel=e=>{if(saving)e.preventDefault();};
  dialog.onclose=()=>{request++;};
  function constraints(){
    const media=$('video').checked||$('danmaku').checked||$('subtitles').checked;
    $('captions').hidden=$('captions').disabled=!$('subtitles').checked;
    $('lang-field').hidden=$('lang').disabled=$('languages').value!=='custom';
    $('quality').disabled=!$('video').checked;
    $('parts').disabled=!media;
    $('options').disabled=!media;
    const full=$('mode').value==='full',range=$('limit-mode').value;
    const skip=$('reply-filter').value==='without';
    const expand=full||(!skip&&['all','page'].includes($('reply-mode').value));
    $('rules').hidden=$('rules').disabled=!$('comments').checked;
    $('size').hidden=$('conditions').hidden=full;
    $('count-field').hidden=$('limit').disabled=full||range!=='count';
    $('percent-field').hidden=$('percent').disabled=full||range!=='percent';
    $('min-likes').disabled=full;
    const allowStop=canStop($('mode').value,range);
    const smart=allowStop&&$('smart-stop').checked;
    $('stop').hidden=$('smart-stop').disabled=!allowStop;
    $('empty-page-limit').disabled=!smart;
    $('reply-field').hidden=full||skip;
    $('threads').hidden=!full&&skip;
    $('priority').hidden=!expand;
    let hint=full?'逐页读取全部主评论与回复，忽略点赞、回复条件和上限。只有完整成功才核对消失，可能耗时很长。':{
      percent:'需要读完主评论列表，按符合条件的数量计算比例并向上取整。想更快完成可选「前 N 条」。',
      count:'按顺序筛选，达到上限即停止。',
      page:'只筛选平台返回的第一页主评论。',
      all:smart?'保留已读页面中符合条件的主评论。':'读完主评论列表，保留所有符合条件的主评论。'
    }[range];
    if(smart)hint+=' 新增匹配时重新计数，提前停止可能漏掉后续高赞评论。';
    if(expand)hint+=$('roots-first').checked?' 先保存入选主楼，再逐楼下载回复。':' 每批主楼保存后立即补充回复。';
    $('mode-help').textContent=hint+' 分页异常自动重试 3 次，仍异常则保留已读结果并标记为部分完成。';
  }
  form.onchange=constraints;
  async function show(bv){
    if(dialog.open)return;
    const token=++request;
    custom=null;
    $('title').textContent=bv?'选择下载内容':'下载设置';
    $('help').textContent=bv?'正在读取投稿…':'正在读取本机配置…';
    $('error').textContent=$('suggestion').textContent='';
    $('submit').disabled=true;
    $('submit').textContent=bv?'加入队列':'保存设置';
    $('options').hidden=!bv;
    $('paths').hidden=$('paths').disabled=!!bv;
    $('parts-label').hidden=!!bv;
    choices.replaceChildren();
    form.classList.add('dl-pending');
    dialog.showModal();
    try{
      const [v,info]=await Promise.all([api('/api/downloads/settings'),bv?write('/api/downloads/preview',{BV:bv}):null]);
      if(token!==request||!dialog.open)return;
      custom=info;
      $('help').textContent=bv?info.Title+' · 仅本次生效':'保存到工作目录的 config.json，仅影响新任务。已保存的投稿沿用原目录。';
      for(const key of ['video','comments','danmaku','subtitles'])$(key).checked=v[key];
      const sub=v.subtitle_options||{human:true,ai:true,database:true,srt:true,languages:'all'};
      for(const key of ['human','ai','database','srt','raw'])$(key).checked=sub[key];
      $('languages').value=['zh','all'].includes(sub.languages)?sub.languages:'custom';
      $('lang').value=$('languages').value==='custom'?sub.languages:'';
      for(const key of ['parts','root','tools'])$(key).value=v[key];
      $('mode').value=v.comment_mode;
      $('limit').value=v.hot_limit;
      $('limit-mode').value=v.limit_mode;
      $('percent').value=v.percent;
      $('min-likes').value=v.min_likes;
      $('reply-filter').value=v.reply_filter;
      $('reply-mode').value=v.reply_mode;
      $('roots-first').checked=v.roots_first;
      $('smart-stop').checked=!!v.smart_stop;
      $('empty-page-limit').value=v.empty_page_limit??3;
      const heights=[360,480,720,1080,2160,v.height];
      $('quality').replaceChildren(...[...new Set(heights)].sort((a,b)=>a-b).map(h=>new Option(h+'p',h)));
      $('quality').value=v.height;
      if(info)for(const p of info.Pages){
        const box=check(choices,'P'+p.Page+'  '+p.Part,v.parts==='all'||p.Page===1);
        box.value=p.Page;
      }
      constraints();
      form.classList.remove('dl-pending');
      $('submit').disabled=false;
      if(!bv&&!v.tools){
        const path=await api('/api/downloads/tools').catch(()=>'');
        if(token===request&&dialog.open&&path&&!$('tools').value){
          $('suggestion').replaceChildren('检测到 '+path+' ',button('填入目录',()=>{
            $('tools').value=path;$('suggestion').textContent='请确认该目录中的工具可信，再保存设置。';
          }));
        }
      }
    }catch(e){if(token===request){$('help').textContent='';$('error').textContent=e.message;}}
  }
  form.onsubmit=async e=>{
    e.preventDefault();
    if(saving||$('submit').disabled)return;
    $('error').textContent='';
    const video=$('video').checked,comments=$('comments').checked,danmaku=$('danmaku').checked;
    const subtitles=$('subtitles').checked;
    const languages=$('languages').value==='custom'?$('lang').value.trim():$('languages').value;
    const sub={languages};
    for(const key of ['human','ai','database','srt','raw'])sub[key]=$(key).checked;
    const height=+$('quality').value;
    const number=(key,fallback)=>$(key).validity.valid&&$(key).value!==''?+$(key).value:fallback;
    const rule={comment_mode:$('mode').value,limit_mode:$('limit-mode').value,
      hot_limit:number('limit',100),percent:number('percent',30),min_likes:number('min-likes',10),
      smart_stop:$('smart-stop').checked,empty_page_limit:number('empty-page-limit',3),
      reply_filter:$('reply-filter').value,reply_mode:$('reply-mode').value,roots_first:$('roots-first').checked};
    if(!video&&!comments&&!danmaku&&!subtitles){$('error').textContent='至少选择一项内容。';return;}
    saving=$('submit').disabled=true;
    try{
      if(subtitles&&(!sub.human&&!sub.ai||!sub.srt&&!sub.database&&!sub.raw))throw Error('字幕来源和保存格式各至少选择一项。');
      if(subtitles&&!languages)throw Error('请填写字幕语言代码。');
      let receipt;
      if(custom){
        const pages=video||danmaku||subtitles?[...choices.querySelectorAll('input:checked')].map(el=>+el.value):[];
        if((video||danmaku||subtitles)&&!pages.length)throw Error('请选择分 P。');
        receipt=await submit(api,'/api/downloads',{BV:custom.Bvid,Pages:pages,CIDs:pages.map(p=>custom.Pages[p-1].CID),Video:video,Comments:comments,Danmaku:danmaku,Subtitles:subtitles,Subtitle:subtitles?sub:undefined,Height:height,Rule:comments?rule:undefined});
      }else{
        await write('/api/downloads/settings',{root:$('root').value.trim(),tools:$('tools').value.trim(),
          video,comments,danmaku,subtitles,subtitle_options:sub,height,parts:$('parts').value,...rule},'PUT');
      }
      dialog.close();afterSave(receipt);
    }catch(e){$('error').textContent=e.message;}
    finally{saving=$('submit').disabled=false;}
  };
  document.querySelectorAll('[data-download-settings]').forEach(b=>b.onclick=()=>show());
  return show;
}

// 先按 BV 选出当前任务，再筛选。置顶只改变队列次序，不能让旧记录重新获得操作入口。
export function taskGroups(tasks,scope=''){
  const groups=new Map();
  tasks.forEach((task,index)=>{
    if(!groups.has(task.BV))groups.set(task.BV,[]);
    groups.get(task.BV).push({task,index});
  });
  const active=[],history=[];
  for(const entries of groups.values()){
    const current=t=>t.Volatile?2:Number(scopes.active.includes(t.Status)||t.Status==='已暂停');
    entries.sort((a,b)=>current(b.task)-current(a.task)||(b.task.Sequence||0)-(a.task.Sequence||0)||b.task.Created-a.task.Created||b.index-a.index);
    const [{task,index},...previous]=entries;
    if(scope&&!scopes[scope]?.includes(task.Status))continue;
    const group={task,index,previous:previous.map(e=>e.task)};
    (scopes.active.includes(task.Status)?active:history).push(group);
  }
  active.sort((a,b)=>a.index-b.index);
  history.sort((a,b)=>b.task.Created-a.task.Created||b.index-a.index);
  return active.concat(history);
}

// 兼容已有队列的已读计数。没有读数证据的早期任务只能显示本次未保存。
export function itemResult(it,state){
  if(state!=='完成')return {label:state,status:state};
  if(it.Outcome==='smart_stop')return {label:'已按设置停止',status:state};
  if(it.Kind==='字幕'&&!it.Count)return {label:it.Outcome==='filtered'?'筛选后为空':'暂无字幕',status:'无数据'};
  if(it.Gaps)return {label:'部分回复未取全',status:'部分完成'};
  if(it.Kind==='评论'&&it.Count===0){
    if(it.Outcome==='filtered'||it.Scanned>0&&it.Matched===0)return {label:'筛选后为空',status:'无数据'};
    if(it.Outcome==='empty'||it.RootsDone&&it.Scanned===0)return {label:'平台未返回可见评论',status:'无数据'};
    return {label:'本次未保存评论',status:'无数据'};
  }
  if(it.Kind==='弹幕'&&it.Count===0)return {label:it.Segments?'平台未返回可见弹幕':'本次未保存弹幕',status:'无数据'};
  return {label:state,status:state};
}

function diagnostics(it,key,open){
  const details=node('details','','dl-diagnostics');
  details.dataset.fold=key;
  details.open=open.has(key);
  details.append(node('summary','诊断记录（'+it.Diagnostics.length+'）'));
  for(const d of [...it.Diagnostics].reverse()){
    const attempt=d.Attempt?'第 '+d.Attempt+' 次尝试':'';
    const exit=d.Exit>0?'退出码 '+d.Exit:'';
    details.append(node('small',[date(d.At),attempt,d.Stage,d.Code,exit].filter(Boolean).join(' · ')),node('span',d.Reason));
  }
  return details;
}

function taskRow(t,act,available,open,previous=false){
  const row=node('article','','dl-task'),header=node('div','','dl-row'),info=node('div','','dl-grow');
  const status=node('span',t.Stage||t.Status,'dl-status');
  status.dataset.status=t.Status;
  const link=node('a',t.Info.Title||t.BV,'dl-name');link.href='#videos/'+t.BV;
  const name=node('div','','dl-name-line');name.append(status,link);
  info.append(name,node('small',[t.BV,date(t.Created),taskScope(t)].filter(Boolean).join(' · ')));
  header.append(info);
  if(available&&!previous){
    const watch=node('a','本地查看','button secondary');
    watch.href='#local/'+t.BV;
    header.append(watch);
  }
  if(t.Volatile){
    const retry=t.NextAttemptAt&&t.Status==='等待中'?'下次尝试 '+date(t.NextAttemptAt):'';
    const hint=[t.Message,retry].filter(Boolean).join(' · ');
    if(hint)info.append(node('small',hint,'dl-message'));
  }
  const actions=t.Volatile&&t.Status==='失败'?['retry','cancel']:controls[t.Status]||['retry'];
  if(!previous)for(const action of actions)header.append(button(actionTitles[action],()=>act(t.ID,action)));
  row.append(header);
  const items=node('div','','dl-items');
  for(const it of t.Items){
    const label=(it.Page&&t.Info.Pages.length>1?'P'+it.Page+' ':'')+it.Kind;
    const entry=node('div','','dl-item');
    const state=['已暂停','已取消'].includes(t.Status)&&['等待中','运行中'].includes(it.Status)?t.Status:it.Status;
    const result=itemResult(it,state);
    entry.dataset.status=result.status;
    entry.append(node('b',label),node('span',result.label));
    let info='';
    if(it.Kind==='评论'){
      if(it.Scanned>0)entry.append(node('small','已读 '+it.Scanned+' 条主评论 · 符合 '+it.Matched+' 条'));
      if(state==='运行中'&&it.RootsDone)entry.append(node('small','正在处理回复'));
      if(it.Roots>0)info='已保存 '+it.Roots+(t.HotLimit?' / '+t.HotLimit:'')+' 条主评论 · '+(it.Count-it.Roots)+' 条回复';
      else if(it.Count)info=it.Count+' 条';
    }else if(it.Kind==='字幕'){
      if(it.Count)info='已保存 '+it.Count+' 条字幕轨道';
    }else if(it.Kind==='弹幕'){
      info=[it.Segments?'已读取 '+it.Segments+' 段':'',it.Count?'已保存 '+it.Count+' 条':''].filter(Boolean).join(' · ');
    }else{
      if(it.Stage&&state==='运行中'){
        entry.append(node('small',it.Stage+(it.Attempt>1?' · 第 '+it.Attempt+' 次尝试':''),'dl-phase'));
      }
      if(it.Bytes)info=(it.Bytes/1048576).toFixed(1)+' MiB';
    }
    if(it.Added||it.Missing||it.Restored)info+=' · 新增 '+it.Added+' / 消失 '+it.Missing+' / 恢复 '+it.Restored;
    if(info)entry.append(node('small',info));
    if(it.Message){
      const legacy=it.Message==='媒体下载或合并失败，请检查权限、画质和磁盘空间'&&!it.Diagnostics?.length;
      entry.append(node('small',legacy?'旧版未记录具体失败原因。'+(previous?'':'重试时将记录诊断信息。'):it.Message,'dl-message'));
    }
    if(it.Diagnostics?.length)entry.append(diagnostics(it,'issue-'+t.ID+'-'+it.Page,open));
    items.append(entry);
  }
  row.append(items,node('small',t.Dir,'dl-path'));
  return row;
}

// 列表、详情和下载页共用入口。只传 BV，由 Agent 读取入队时的下载设置。
// 仅在提交应答丢失后保留原键，用户主动重试时才会重发。
const uncertain=new Map();
async function submit(api,path,data){
  const body=JSON.stringify(data),key=path+body;
  const id=uncertain.get(key)||globalThis.crypto?.randomUUID?.();
  try{
    const result=await api(path,{method:'POST',body,headers:id?{'Idempotency-Key':id}:{}});
    uncertain.delete(key);
    return result;
  }catch(error){
    if(!error.transport)throw error;
    if(id){
      if(uncertain.size>=256)uncertain.delete(uncertain.keys().next().value);
      uncertain.set(key,id);
    }
    throw Object.assign(Error('提交结果待确认，请重连后核对下载队列。'),{uncertain:true});
  }
}
export function quickDownload(api,BV){
  return submit(api,'/api/downloads/quick',{BV});
}
function receiptText(result){
  if(result.volatile)return (result.existing?'该投稿已有请求，':'已受理，')+(result.stage||'待转入')+'。转入前请保持 Agent 运行。';
  return result.existing?'该投稿已有任务 · '+result.status:'已加入下载队列。';
}

export function initDownloads(api,notify){
  const write=(path,data={},method='POST')=>api(path,{method,body:JSON.stringify(data)});
  let active=false,version=0,detailSeq=0,selected='',busy=false,last='',watchID='';
  const dialog=initSettings(api,write,added=>{
    const text=added?receiptText(added):'下载设置已保存。';
    watchID=added?.volatile?added.id:'';
    if(location.hash==='#downloads'){
      if(added)$('filter').value='';
      $('note').textContent=text;
      run(refresh)();
    }else notify(text);
  });
  $('filter').onchange=run(refresh);
  function navigate(){
    const route=routeForHash(location.hash);
    const bv=route.view==='detail'&&route.kind==='video'?route.id:'';
    if(bv!==selected){
      selected=bv;detailSeq++;busy=false;
      $('detail').textContent='↓ 下载投稿';$('feedback').hidden=true;
    }
    $('quick').hidden=!bv;
    $('detail').disabled=!active||busy;
    if(route.view==='downloads'&&active){$('filter').value='';run(refresh)();}
    else if(route.view!=='downloads')version++;
  }
  function feedback(message,error=false){
    const box=$('feedback');
    box.hidden=false;box.classList.toggle('dl-danger',error);
    box.querySelector('span').textContent=message;
    box.querySelector('a').hidden=error;
  }
  $('detail').onclick=async()=>{
    if(!active||busy||!selected)return;
    const token=++detailSeq;
    busy=$('detail').disabled=true;$('detail').textContent='正在加入…';$('feedback').hidden=true;
    try{
      const result=await quickDownload(api,selected);
      if(token===detailSeq)feedback(receiptText(result));
    }catch(e){if(token===detailSeq)feedback(e.message,true);}
    finally{if(token===detailSeq){busy=false;$('detail').disabled=!active;$('detail').textContent='↓ 下载投稿';}}
  };
  window.addEventListener('hashchange',navigate);navigate();
  $('search').onsubmit=run(async()=>{
    const btn=$('search').querySelector('button');
    if(btn.disabled)return;
    btn.disabled=true;watchID='';$('note').textContent='正在提交…';
    try{
      const result=await quickDownload(api,$('bv').value.trim());
      $('note').textContent=receiptText(result);watchID=result.volatile?result.id:'';
      $('filter').value='';await refresh();
    }finally{btn.disabled=false;}
  });
  $('custom').onclick=()=>{if($('bv').reportValidity())dialog($('bv').value.trim());};
  async function act(id,action){
    await write('/api/downloads/'+id+'/'+action);watchID='';$('note').textContent='';await refresh();
  }
  async function refresh(){
    const id=++version;
    const [state,settings]=await Promise.all([api('/api/downloads'),api('/api/downloads/settings').catch(()=>null)]);
    if(version!==id)return;
    const scope=$('filter').value;
    if(watchID){
      const item=state.Tasks?.find(t=>t.ID===watchID);
      if(item){
        $('note').textContent=item.Volatile?'已受理，'+item.Stage+'。转入前请保持 Agent 运行。':'已加入下载队列。';
        if(!item.Volatile)watchID='';
      }else{watchID='';$('note').textContent='未查到刚才的受理记录，请核对队列。';}
    }
    const key=JSON.stringify([scope,state,settings]);if(last===key)return;
    $('summary').textContent=settings?'默认下载  ·  '+downloadSummary(settings):'下载设置读取失败，请检查 config.json。';
    const tasks=$('tasks'),all=state.Tasks||[];
    const groups=taskGroups(all,scope);
    const attempts=groups.reduce((n,g)=>n+1+g.previous.length,0);
    const pending=all.filter(t=>t.Volatile).length;
    $('count').textContent=groups.length+' 个投稿 · '+attempts+' 次任务'+(pending?' · 退出 Agent 会丢失 '+pending+' 个未转入请求':'');
    const open=new Set([...tasks.querySelectorAll('details[open]')].map(el=>el.dataset.fold));
    tasks.replaceChildren();
    if(!groups.length)tasks.append(node('p',all.length?'没有符合筛选条件的任务。':'暂无任务。可以在视频详情直接下载，或在上方输入 BV 号。','dl-empty'));
    for(const {task,previous} of groups){
      const row=taskRow(task,act,state.Archives?.[task.BV],open);
      if(previous.length){
        const details=node('details','','dl-history');
        details.dataset.fold='history-'+task.BV;
        details.open=open.has(details.dataset.fold);
        details.append(node('summary','历史任务（'+previous.length+'）'));
        const fill=()=>{
          if(!details.open||details.childElementCount>1)return;
          for(const old of previous)details.append(taskRow(old,act,false,open,true));
        };
        details.ontoggle=fill;
        fill();
        row.append(details);
      }
      tasks.append(row);
    }
    last=key;
  }
  setInterval(()=>{if(active&&location.hash==='#downloads'&&!document.hidden&&!$('dialog').open)run(refresh)();},3000);
  return {custom:dialog,connect(value){if(active!==value){active=value;navigate();}}};
}
