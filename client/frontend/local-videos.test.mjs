// 本地归档深链和平台视频详情相互独立，回放只构造本机读取路径。
import test from 'node:test';
import assert from 'node:assert/strict';
import {routeForHash} from './view.mjs';
import {cardState,threadURL} from './local-videos.js';
import {duration} from './local-player.js';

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
