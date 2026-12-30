// cards.js 共用 UP、视频卡片及横排资料；密度决定层级，管理只改变本地关注。
// 卡片见 docs/client-catalog.md，新投稿分组行见 docs/client-new-uploads.md。
import {compactNumber,signedNumber,detailHref,publishedAt} from './view.mjs';

const statusNames={ok:'观测正常',running:'正在采集',pending:'等待采集',recovered:'已恢复',stale:'数据较旧',paused:'已暂停',unavailable:'暂不可用',not_recorded:'尚未记录'};
export function cardStatus(item) {return item?statusNames[item.status]||(item.metadata_source?'当前资料已获取':item.tracking?'服务器跟踪中':'未在公共跟踪'):'待获取资料';}
// 行列表和库卡片共用图片占位、缓存与可见区域解析，缺失封面也有统一回退。
export function createEntityMedia({kind,id,name='',cover='',seq=0,images,resolveImages=true}) {
  const creator=kind==='creator',media=document.createElement('span');
  media.className='entity-avatar'+(creator?'':' video-placeholder');media.textContent=creator?(name||id).slice(0,1):'▷';
  images.show(media,{kind,id,seq:seq||0,url:cover||'',resolve:resolveImages});return media;
}
// renderEntityRow 是 UP 分组和视频明细的横排行；资料格式和图片行为与库卡片保持一致。
export function renderEntityRow({item,kind,images,actions=[]}) {
  const node=(tag,text,cls)=>{const el=document.createElement(tag);if(text!=null)el.textContent=text;if(cls)el.className=cls;return el;};
  const row=node('div',null,`entity-row ${kind}-row`),href=detailHref(kind,item.id),media=node('a',null,'entity-row-cover');media.href=href;media.setAttribute('aria-label',item.name||item.id);
  media.append(createEntityMedia({kind,id:item.id,name:item.name,cover:item.cover,seq:item.seq,images}));
  const info=node('div',null,'entity-row-info'),title=node('a',item.name||item.id,'entity-title');title.href=href;title.title=item.name||item.id;
  const meta=kind==='creator'?`UID ${item.id}${Number.isFinite(item.metric)?` · ${compactNumber(item.metric)} 粉丝`:''}`:`${publishedAt(item.published_at)} · 播放 ${compactNumber(item.metric)} · ${item.id}`;
  info.append(title,node('p',meta,'entity-row-meta'));row.append(media,info);
  if(actions.length){const controls=node('div',null,'entity-row-actions');controls.append(...actions);row.append(controls);}
  return row;
}
export function renderCards({container,data,kind,publicMode,button,images,onAdd,onRefresh,onRetry,onRemove,onScan,downloadAction,resolveImages=true,followErrors}) {
  const node=(tag,text,className)=>{const el=document.createElement(tag);if(text!=null)el.textContent=text;if(className)el.className=className;return el;};
  const fragment=document.createDocumentFragment();
  for(const follow of data.items) {
    const item=publicMode?follow:(follow.current?.item||follow.summary||follow.data?.item),followed=publicMode?follow.followed:true,creator=kind==='creator';
    const external=kind==='video'&&item?.recorded===false;
    const href=external?'https://www.bilibili.com/video/'+follow.id:detailHref(kind,follow.id,publicMode?'public':'');
    const card=node('article',null,'entity-card '+kind+'-card'),top=node('div',null,'entity-top'+(creator?'':' video-top'));
    const avatar=createEntityMedia({kind,id:follow.id,name:item?.name,seq:item?.seq,cover:item?.cover,images,resolveImages});top.append(avatar);
    const title=node('a',item?.name||follow.id,'entity-title');title.href=href;
    if(external){title.target='_blank';title.rel='noopener noreferrer';}
    const identity=node('p',(creator?'UID ':'')+follow.id+(item?.owner_name?' · '+item.owner_name:''),'entity-id');
    const basic=node('p',compactNumber(item?.metric)+(creator?' 粉丝':` 播放 · ${compactNumber(item?.comment_count)} 评论`),'entity-basic');
    const stats=node('div',null,'entity-numbers');
    const numbers=[[item?.metric,creator?'粉丝':'播放',false]];
    if(!creator)numbers.push([item?.comment_count,'评论',false]);
    numbers.push([item?.growth,creator?'近7日变化':'7日播放变化',true]);
    for(const [value,label,signed] of numbers) {
      const cell=node('div'),strong=node('strong',signed?signedNumber(value):compactNumber(value),signed?(value>0?'positive':value<0?'negative':''):'');
      strong.title=Number.isFinite(value)?value.toLocaleString('zh-CN'):'暂无数据';cell.append(strong,node('span',label));stats.append(cell);
    }
    const extra=node('div',null,'entity-extra');
    if(creator){extra.append(node('span','近7日投稿 '+compactNumber(item?.recent_videos)),node('small','本地已关注视频范围'));}
    extra.append(node('span',(creator?'最近投稿 ':'发布于 ')+publishedAt(item?.published_at)));
    if(creator)extra.append(node('span','本地已关注视频播放合计 '+compactNumber(item?.video_views)));
    if(item?.metadata_source==='server'||item?.metadata_source==='bilibili+server')extra.append(node('small','当前资料含服务器已有记录兜底'));
    if(item?.history_error)extra.append(node('small',item.history_error));
    if(item?.metadata_error)extra.append(node('small',item.metadata_error));
    const actions=node('div',null,'entity-actions'),details=node('a',external?'在 B站打开 ↗':'查看详情 →','text-button');details.href=href;
    if(external){details.target='_blank';details.rel='noopener noreferrer';}actions.append(details);
    const download=!creator&&downloadAction?.(follow.id,item?.name);
    if(download)actions.append(download.button,download.link);
    if(!followed)actions.append(button('关注',()=>onAdd(kind,follow.id),'button primary'));
    else {
      const more=node('details',null,'card-more'),summary=node('summary','管理');more.append(summary);const menu=node('div',null,'card-menu');
      if(onRefresh)menu.append(button('刷新资料',()=>onRefresh(follow)));
      if(onRetry&&follow.pending_submission)menu.append(button('重试提交',()=>onRetry(follow)));
      if(creator&&onScan)menu.append(button('获取全部视频',()=>onScan(follow.id)));
      if(onRemove)menu.append(button('取消关注',()=>onRemove(follow),'text-button danger'));
      more.append(menu);actions.append(more);
    }
    card.append(top,title,identity,basic,stats,extra);
    if(!publicMode&&follow.current?.available){const current=follow.current;card.append(node('small',`${current.source==='platform'?'平台资料':'服务器最后记录'} · ${current.item.observed_at?new Date(current.item.observed_at).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai'}):'观测时间未知'}`,'muted'));}
    if(!publicMode&&follow.last_error)card.append(node('p',follow.last_error,'follow-error'));
    if(!followed&&followErrors?.has(follow.id))card.append(node('p',followErrors.get(follow.id),'follow-error'));
    if(download)card.append(download.error);
    card.append(actions);
    card.addEventListener('click',event=>{if(!event.target.closest('a,button,summary,details,input,select')&&!getSelection()?.toString())title.click();});
    fragment.append(card);
  }
  if(!data.items.length)fragment.append(node('p',publicMode?'暂无匹配的未关注视频或公开记录。':'暂无匹配的本地关注。','empty-copy'));
  container.replaceChildren(fragment);
}
