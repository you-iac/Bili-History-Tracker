// 本地归档深链和平台视频详情相互独立，回放只构造本机读取路径。
import test from 'node:test';
import assert from 'node:assert/strict';
import {routeForHash} from './view.mjs';
import {cardState,threadURL} from './local-videos.js';
import {duration,readBulletWindow,bulletStart} from './local-player.js';

test('弹幕按毫秒和原始 ID 续读，前一分钟的尾部只用于绘制',async()=>{
  const calls=[];
  const api=async url=>{
    calls.push(new URL(url,'http://localhost').searchParams);
    if(calls.length===1)return {Items:[{MS:53000,ID:'11'},{MS:60000,ID:'9007199254740993'}],More:true};
    return {Items:[{MS:60000,ID:'9007199254740994'},{MS:67777,ID:'5'}],More:false,HasFull:true};
  };
  const {items,hasFull}=await readBulletWindow(api,'/danmaku/123',60000,'visible',()=>true);
  assert.equal(hasFull,true);
  assert.deepEqual(items.map(x=>x.ID),['11','9007199254740993','9007199254740994','5']);
  assert.equal(calls.length,2);
  assert.deepEqual(Object.fromEntries(calls[1]),{window:'1',start:'60000',filter:'visible',after_ms:'60000',after_id:'9007199254740993'});
  for(const [ms,index] of [[53000,0],[60000,1],[60001,3],[67778,4],[0,0]])assert.equal(bulletStart(items,ms),index);
  assert.equal(bulletStart([],0),0);
});

test('切换分 P 后不再续读旧弹幕，异常游标终止并允许重试',async()=>{
  let calls=0;
  const api=async()=>{calls++;return {Items:[{MS:1,ID:'1'}],More:true};};
  assert.equal(await readBulletWindow(api,'/a',0,'all',()=>false),null);
  assert.equal(calls,1);
  await assert.rejects(readBulletWindow(api,'/a',0,'all',()=>true),/未向前/);
  assert.equal(calls,3);
  await assert.rejects(readBulletWindow(async()=>({Items:[],More:true}),'/a',0,'new',()=>true),/缺少标识/);
});

test('侧栏分开下载与本地视频，播放按 BV 导航且不继承公开范围',()=>{
  const id='BV17x411w7KC';
  assert.equal(routeForHash('#downloads').view,'downloads');
  assert.equal(routeForHash('#local').view,'local');
  assert.deepEqual(routeForHash('#local/'+id+'?scope=public'),{view:'watch',kind:'video',id,scope:'',section:'local',hash:'#local/'+id});
  assert.equal(routeForHash('#videos/'+id).view,'detail');
  for(const bad of ['#local/123','#local/'+id+'/foo','#local/../../downloads'])assert.equal(routeForHash(bad).view,'overview');
});

test('本地卡片能区分损坏目录、只保存互动和长视频',()=>{
  assert.equal(cardState({Unavailable:true}),'目录不可用');
  assert.equal(cardState({Danmaku:true,Comments:true}),'评论 · 弹幕');
  assert.equal(cardState({Videos:2,Duration:3661}),'1:01:01');
  assert.equal(cardState({UnavailableVideos:1,Comments:true}),'视频不可用');
  assert.equal(cardState({Videos:1,Duration:90,UnavailableVideos:1}),'01:30');
  assert.equal(duration(8.95),'00:08');
});

test('主楼排序与筛选分离，楼中楼保留大整数标识，变化记录单独分页',()=>{
  const base='/api/archives/BV17x411w7KC';
  assert.equal(threadURL(base,'all','likes',1),base+'/comments?threads=1&page=1&order=likes');
  assert.equal(threadURL(base,'new','time',1),base+'/comments?threads=1&page=1&order=time&filter=new&all=1');
  assert.equal(threadURL(base,'missing','time',3,'9007199254740993'),base+'/replies/9007199254740993?threads=1&page=3');
  assert.equal(threadURL(base,'changes','likes',2),base+'/changes?page=2');
});
