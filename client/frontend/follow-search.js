// 添加关注时才搜索服务器已收录的记录；个人库不依赖此查询。
export function initFollowSearch({api,add,document:doc=document}) {
  const $=id=>doc.getElementById(id), panel=$('follow-search-panel'), form=$('follow-search-form'),
    input=$('follow-search-input'), note=$('follow-search-note'), rows=$('follow-search-results'),
    paging=$('follow-search-pages'), previous=$('follow-search-previous'), next=$('follow-search-next');
  let server='', busy=false, kind='creator', query='', result=null, request=null, active=false;

  function controls() {
    input.disabled=$('follow-search-submit').disabled=!server||busy;
    paging.hidden=!result||result.total<=result.limit;
    previous.disabled=busy||!!request||!result||result.page<=1;
    next.disabled=busy||!!request||!result||result.page*result.limit>=result.total;
    for(const button of rows.querySelectorAll('button'))button.disabled=busy||!server||button.dataset.followed==='true';
  }
  function cancel() {const old=request;request=null;old?.abort();}
  function reset() {
    cancel();query='';result=null;rows.replaceChildren();
    note.textContent=server?'输入关键词或标识后搜索。':'配置服务器后可搜索；仍可直接按 UID 或 BV 号添加关注。';
    controls();
  }
  function render() {
    rows.replaceChildren();
    for(const item of result.items) {
      const row=doc.createElement('div'), info=doc.createElement('div'), name=doc.createElement('strong'),
        label=doc.createElement('span'), button=doc.createElement('button');
      row.className='compact-item';info.className='compact-info';
      name.textContent=item.name||item.id;label.textContent=kind==='creator'?'UID '+item.id:item.id;
      info.append(name,label);
      button.type='button';button.className='button secondary';
      const showFollowed=()=>{button.dataset.followed=String(Boolean(item.followed));button.textContent=item.followed?'已关注':'关注';};
      showFollowed();
      button.addEventListener('click',async()=>{
        if(!active||busy||item.followed)return;
        const found=await add(kind,item.id);
        if(found){item.followed=true;showFollowed();controls();}
      });
      row.append(info,button);rows.append(row);
    }
    note.textContent=result.total?`第 ${result.page} / ${Math.ceil(result.total/result.limit)} 页 · 共 ${result.total} 项`:'服务器没有匹配的记录。若已有 UID 或 BV 号，可在上方直接添加。';
  }
  async function search(value,page) {
    if(!active||!server||busy)return;
    const wanted=value.trim();
    if(!wanted){reset();return;}
    cancel();
    const controller=new AbortController();
    request=controller;query=wanted;result=null;rows.replaceChildren();
    note.textContent='正在搜索服务器记录…';controls();
    try {
      const data=await api('/api/remote/search?'+new URLSearchParams({kind,q:wanted,page:String(page)}),
        {signal:AbortSignal.any([controller.signal,AbortSignal.timeout(25000)])});
      if(request!==controller)return;
      result=data;render();
    }catch(error){
      if(request===controller)note.textContent=error.message;
    }finally{
      if(request===controller){request=null;controls();}
    }
  }
  form.addEventListener('submit',event=>{event.preventDefault();void search(input.value,1);});
  input.addEventListener('input',reset);
  previous.addEventListener('click',()=>{if(result&&result.page>1)void search(query,result.page-1);});
  next.addEventListener('click',()=>{if(result&&result.page*result.limit<result.total)void search(query,result.page+1);});
  return {
    open(nextKind) {
      active=true;kind=nextKind;input.value='';panel.open=false;
      $('follow-search-label').textContent=kind==='creator'?'UP 主名称或 UID':'视频标题或 BV 号';
      input.placeholder=kind==='creator'?'例如：输入 UP 主名称':'例如：输入视频标题';
      reset();
    },
    close(){active=false;reset();},
    setAvailable(state) {
      busy=state.busy;
      if(server!==state.server){server=state.server;reset();}else controls();
    },
  };
}
