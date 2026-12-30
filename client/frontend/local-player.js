// 本地分 P 播放与弹幕。切换或离开时释放媒体，旧分钟的请求不能覆盖当前画面。
export function duration(seconds) {
  const t=Math.max(0,Math.floor(seconds||0));
  const clock=[Math.floor(t/60)%60,t%60].map(v=>String(v).padStart(2,'0')).join(':');
  return t>=3600?Math.floor(t/3600)+':'+clock:clock;
}

// 通过已登记的轨道读取本地时间轴。切换分 P 或语言后，忽略旧请求。
function captions({api,base,cid,tracks,host,side,video,playable}){
  if(!tracks.length)return ()=>{};
  const panel=document.createElement('details');
  panel.className='lv-bullets lv-transcript';
  panel.open=!playable;
  panel.innerHTML='<summary>字幕文本 <small></small></summary><div class="lv-lines"></div>';
  side.prepend(panel);
  const list=panel.querySelector('.lv-lines'),note=panel.querySelector('small');
  const label=document.createElement('label'),picker=document.createElement('select');
  picker.setAttribute('aria-label','字幕语言');
  label.append('字幕',picker);
  host.querySelector('.lv-controls').append(label);
  picker.add(new Option('关闭',''));
  for(const tr of tracks)picker.add(new Option(tr.Label+' · '+tr.Source,tr.Key));
  picker.value=(tracks.find(t=>t.Source==='人工'&&t.Language.startsWith('zh'))||tracks[0]).Key;
  let version=0;
  const layer=playable?video.addTextTrack('subtitles','本地字幕'):null;
  picker.onchange=async()=>{
    const current=++version,key=picker.value;
    list.replaceChildren();
    panel.hidden=!key;
    if(layer){
      layer.mode='hidden';
      for(const cue of Array.from(layer.cues||[]))layer.removeCue(cue);
      layer.mode='disabled';
    }
    if(!key)return;
    note.textContent='正在加载…';
    try{
      const rows=await api(base+'/subtitles/'+cid+'?track='+encodeURIComponent(key));
      if(current!==version)return;
      const fragment=document.createDocumentFragment();
      for(const r of rows){
        const line=document.createElement('button'),time=document.createElement('time');
        line.type='button';line.disabled=!playable;
        time.textContent=duration(r.Start/1000);
        line.append(time,r.Content);
        if(playable){
          line.onclick=()=>{video.currentTime=r.Start/1000;};
          const text=r.Content.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;');
          layer.addCue(new VTTCue(r.Start/1000,r.End/1000,text));
        }
        fragment.append(line);
      }
      list.append(fragment);
      if(layer)layer.mode='showing';
      note.textContent=rows.length+' 句';
    }catch{
      if(current===version){note.textContent='无法读取本地字幕，请尝试更新投稿';panel.open=true;}
    }
  };
  void picker.onchange();
  return ()=>{version++;if(layer)layer.mode='disabled';};
}

// 只在当前分钟、分 P 和筛选仍有效时继续取下一页。ID 全程使用字符串。
export async function readBulletWindow(api,path,start,filter,current){
  const query=new URLSearchParams({window:'1',start:String(start),filter});
  const items=[];
  for(;;){
    const page=await api(path+'?'+query);
    if(!current())return null;
    const prev=items.at(-1),first=page.Items[0];
    if(prev&&(!first||first.MS<prev.MS||first.MS===prev.MS&&first.ID<=prev.ID)){
      throw Error('弹幕分页未向前推进');
    }
    items.push(...page.Items);
    if(!page.More)return {items,hasFull:page.HasFull};
    const last=items.at(-1);
    if(!last?.ID)throw Error('弹幕分页缺少标识');
    query.set('after_ms',String(last.MS));
    query.set('after_id',last.ID);
  }
}

// 每帧只检查仍可能在画面内的弹幕，跳转和倒放时也从时间轴重新定位。
export function bulletStart(items,ms){
  let left=0,right=items.length;
  while(left<right){
    const mid=Math.floor((left+right)/2);
    if(items[mid].MS<ms)left=mid+1;
    else right=mid;
  }
  return left;
}

export function mountPlayer({api,base,cid,part,unavailable=false,host,side,tracks=[]}) {
  host.innerHTML=`
    <div class="lv-screen"><video controls playsinline preload="metadata"></video><canvas aria-hidden="true"></canvas></div>
    <div class="lv-no-video" hidden>此分 P 未保存视频</div>
    <div class="lv-controls">
      <label><input type="checkbox" checked> 弹幕</label>
      <select aria-label="弹幕范围"><option value="all">全部本地</option><option value="visible">上次完整核对</option><option value="new">本次新增</option></select>
      <details><summary>弹幕设置</summary><div class="lv-options">
        <label>透明度<input type="range" min="0" max="100" value="90"></label>
        <label>字号<input type="range" min="12" max="42" value="23"></label>
        <label>密度<input type="range" min="1" max="24" value="12"></label>
      </div></details>
      <button class="lv-link" type="button">网页全屏</button>
    </div>`;
  side.innerHTML=`<details class="lv-bullets" open><summary>弹幕列表 <small></small></summary>
    <div class="lv-minute"><button type="button">上一分钟</button><span></span><button type="button">下一分钟</button></div>
    <div class="lv-lines"></div></details>`;
  const video=host.querySelector('video'),canvas=host.querySelector('canvas'),screen=host.querySelector('.lv-screen');
  const context=canvas.getContext('2d'),enabled=host.querySelector('input'),filter=host.querySelector('select');
  const [opacity,size,density]=host.querySelectorAll('input[type=range]');
  const lines=side.querySelector('.lv-lines'),count=side.querySelector('small'),stamp=side.querySelector('.lv-minute span');
  const [prev,next]=side.querySelectorAll('button'),full=host.querySelector('button');
  let minute=-1,rows=[],serial=0,frame=0,closed=false,pager=null;
  const start=()=>Math.min(maxMinute,Math.floor(video.currentTime/60));
  const maxMinute=Math.max(0,Math.ceil(part.Duration/60)-1);

  function draw(){
    if(closed||!part.File)return;
    const w=screen.clientWidth,h=screen.clientHeight;
    if(canvas.width!==w||canvas.height!==h){canvas.width=w;canvas.height=h;}
    context.clearRect(0,0,w,h);
    if(!enabled.checked)return;
    context.font='bold '+size.value+'px sans-serif';
    context.globalAlpha=opacity.value/100;
    context.lineWidth=3;
    context.lineJoin='round';
    let line=0;
    const now=video.currentTime;
    for(let i=bulletStart(rows,now*1000-7000);i<rows.length;i++){
      const item=rows[i],elapsed=now-item.MS/1000;
      if(elapsed<0)break;
      if(elapsed>7)continue;
      const width=context.measureText(item.Text).width;
      const fixed=item.Mode===5||item.Mode===4;
      const x=fixed?(w-width)/2:w-(w+width)*elapsed/7;
      const top=++line*(+size.value+4),y=item.Mode===4?h-top:top;
      context.fillStyle='#'+(item.Color&0xffffff).toString(16).padStart(6,'0');
      context.strokeText(item.Text,x,y);context.fillText(item.Text,x,y);
      if(line>=+density.value)break;
    }
  }
  function animate(){
    if(closed||video.paused)return;
    draw();frame=requestAnimationFrame(animate);
  }
  function seek(n){
    if(part.File)video.currentTime=n*60;
    void read(n);
  }
  function showLines(current){
    const perPage=200,pages=Math.ceil(current.length/perPage);
    let offset=0;
    function render(){
      const fragment=document.createDocumentFragment();
      for(const r of current.slice(offset,offset+perPage)){
        const b=document.createElement('button'),at=document.createElement('time');
        b.type='button';at.textContent=duration(r.MS/1000);
        b.append(at,r.Text+(r.Status==='正常'?'':' · '+r.Status));
        b.disabled=!part.File;
        b.onclick=()=>{video.currentTime=r.MS/1000;};
        fragment.append(b);
      }
      lines.replaceChildren(fragment);
      lines.scrollTop=0;
      if(pager){
        pager.querySelector('span').textContent=(offset/perPage+1)+' / '+pages;
        pager.firstElementChild.disabled=offset===0;
        pager.lastElementChild.disabled=offset+perPage>=current.length;
      }
    }
    if(pages>1){
      pager=document.createElement('div');
      pager.className='lv-minute';
      pager.innerHTML='<button type="button">上一页</button><span></span><button type="button">下一页</button>';
      pager.firstElementChild.onclick=()=>{offset-=perPage;render();};
      pager.lastElementChild.onclick=()=>{offset+=perPage;render();};
      lines.after(pager);
    }
    render();
  }

  async function read(n){
    if(n===minute||closed)return;
    minute=n;
    const id=++serial;
    const startMS=n*60000;
    pager?.remove();pager=null;
    stamp.textContent=duration(n*60)+' – '+duration(Math.min((n+1)*60,part.Duration));
    prev.disabled=n===0;next.disabled=n>=maxMinute;
    lines.textContent='正在读取…';count.textContent='';rows=[];draw();
    try{
      const result=await readBulletWindow(api,base+'/danmaku/'+cid,startMS,filter.value,()=>!closed&&id===serial);
      if(!result||closed||id!==serial)return;
      if(filter.value==='visible'&&!result.hasFull){
        lines.textContent='此分 P 暂无完整核对记录';
        return;
      }
      rows=result.items;
      const current=rows.slice(bulletStart(rows,startMS));
      count.textContent='本分钟 '+current.length+' 条';
      if(current.length)showLines(current);
      else lines.textContent='当前分钟没有本地弹幕';
      draw();
    }catch(e){
      if(id===serial&&!closed){
        const retry=document.createElement('button');
        retry.type='button';retry.textContent='重新读取本分钟弹幕';
        retry.onclick=()=>{minute=-1;void read(n);};
        lines.replaceChildren(e.message,retry);
      }
    }
  }

  prev.onclick=()=>seek(Math.max(0,minute-1));
  next.onclick=()=>seek(Math.min(maxMinute,minute+1));
  filter.onchange=()=>{const n=Math.max(0,minute);minute=-1;void read(n);};
  host.querySelector('.lv-controls').oninput=draw;
  full.hidden=!part.File||!screen.requestFullscreen;
  full.onclick=()=>screen.requestFullscreen().catch(()=>{full.textContent='全屏不可用';});
  if(part.File){
    video.onplay=()=>{cancelAnimationFrame(frame);animate();};
    video.ontimeupdate=()=>read(start());
    video.onseeked=()=>{void read(start());draw();};
    video.onerror=()=>{
      const error=host.querySelector('.lv-no-video');
      error.hidden=false;error.textContent='无法播放，请检查本地文件和浏览器支持的编码。';
    };
    video.src=base+'/media/'+cid;
  }else{
    screen.hidden=true;
    const hint=host.querySelector('.lv-no-video');
    if(unavailable)hint.textContent='视频文件缺失或大小异常。请检查本地目录，恢复文件后重新打开此页。';
    hint.hidden=false;
  }
  const resize=new ResizeObserver(draw);
  resize.observe(screen);
  void read(0);
  const stopCaptions=captions({api,base,cid,tracks,host,side,video,playable:!!part.File});
  return ()=>{
    stopCaptions();
    closed=true;cancelAnimationFrame(frame);resize.disconnect();
    video.onerror=null;video.pause();video.removeAttribute('src');video.load();
  };
}
