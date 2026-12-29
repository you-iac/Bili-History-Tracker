// 通过详情入口验证一键入队与过期反馈隔离。网络请求由测试控制完成顺序。
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {downloadSummary,initDownloads,taskScope,taskGroups,itemResult} from './downloads.js';

test('字幕可以单独保存，平台没有字幕和语言不匹配分别显示',()=>{
  assert.match(downloadSummary({subtitles:true,parts:'first',subtitle_options:{languages:'zh'}}),/仅 P1.*字幕.*仅中文/);
  assert.equal(itemResult({Kind:'字幕',Count:0,Outcome:'empty'},'完成').label,'暂无字幕');
  assert.equal(itemResult({Kind:'字幕',Count:0,Outcome:'filtered'},'完成').label,'筛选后为空');
  assert.equal(itemResult({Kind:'字幕',Count:1,Gaps:1},'部分完成').status,'部分完成');
});

test('默认范围和旧任务分别展示，关闭评论后隐藏评论设置',()=>{
  const v={parts:'all',video:true,comments:true,danmaku:true,comment_mode:'hot',hot_limit:80,height:720};
  assert.match(downloadSummary(v),/720p.*全部分 P.*80 条.*弹幕/);
  assert.doesNotMatch(downloadSummary({...v,comments:false}),/评论/);
  assert.equal(taskScope({Comments:true,Full:true}),'完整核对');
  assert.equal(taskScope({Comments:true,HotLimit:80}),'热门前 80 条');
  assert.equal(taskScope({Comments:true}),'最新一页');
});

test('任务展示冻结的筛选规则，完整核对与仅无回复不显示被忽略的范围',()=>{
  const rule={comment_mode:'recent',limit_mode:'percent',percent:30,min_likes:10,reply_filter:'with',reply_mode:'all',roots_first:true};
  const v={comments:true,...rule};
  assert.match(downloadSummary(v),/最新主评论前 30%.*10 赞.*仅有回复.*每楼全部回复.*主楼优先/);
  assert.equal(taskScope({Comments:true,Rule:rule}),downloadSummary(v));
  assert.doesNotMatch(downloadSummary({...v,reply_filter:'without'}),/每楼|优先/);
  assert.equal(downloadSummary({...v,comment_mode:'full'}),'完整核对 · 主楼优先');
});

test('智能停止只在适用范围展示，分页中断不能显示为正常读完',()=>{
  const v={comments:true,comment_mode:'hot',limit_mode:'all',smart_stop:true,empty_page_limit:4};
  assert.match(downloadSummary(v),/连续 4 页/);
  assert.match(taskScope({Comments:true,Rule:{...v,limit_mode:'count',hot_limit:50}}),/连续 4 页/);
  for(const change of [{smart_stop:false},{limit_mode:'percent'},{limit_mode:'page'},{comment_mode:'full'}]){
    assert.doesNotMatch(downloadSummary({...v,...change}),/连续/);
  }
  assert.equal(itemResult({Kind:'评论',Outcome:'partial',Count:0},'部分完成').status,'部分完成');
  assert.equal(itemResult({Kind:'评论',Outcome:'smart_stop',Count:0},'完成').label,'已按设置停止');
});

test('同 BV 折叠历史，只按当前状态筛选，保留活动队列顺序',()=>{
  const tasks=[
    {ID:'new',BV:'b',Created:10,Status:'等待中'},
    {ID:'a',BV:'a',Created:11,Status:'运行中'},
    {ID:'old',BV:'b',Created:10,Status:'部分完成'},
    {ID:'early',BV:'c',Created:4,Status:'失败'},
    {ID:'later',BV:'c',Created:4,Status:'完成'},
    {ID:'d',BV:'d',Created:6,Status:'部分完成'}
  ];
  const groups=taskGroups(tasks);
  assert.deepEqual(groups.map(g=>g.task.ID),['new','a','d','later']);
  assert.deepEqual(groups[0].previous.map(t=>t.ID),['old']);
  assert.deepEqual(groups[3].previous.map(t=>t.ID),['early']);
  assert.deepEqual(taskGroups(tasks,'attention').map(g=>g.task.ID),['d']);
  assert.deepEqual(taskGroups(tasks,'done').map(g=>g.task.ID),['later']);
});

test('同秒建单后置顶不改变历史顺序，重启后仍只允许操作新任务',()=>{
  const tasks=[
    {ID:'new',BV:'b',Created:10,Sequence:2,Status:'已取消'},
    {ID:'old',BV:'b',Created:10,Sequence:1,Status:'失败'},
    {ID:'legacy',BV:'b',Created:10,Status:'完成'}
  ];
  const [group]=taskGroups(tasks);
  assert.equal(group.task.ID,'new');
  assert.deepEqual(group.previous.map(t=>t.ID),['old','legacy']);
  assert.deepEqual(taskGroups(tasks,'done'),[]);
});

test('读到零条、筛选为空、请求失败和缺历史读数分开呈现',()=>{
  const it={Kind:'评论',Count:0,RootsDone:true,Scanned:0,Matched:0};
  assert.equal(itemResult(it,'完成').label,'平台未返回可见评论');
  assert.equal(itemResult({...it,Scanned:15},'完成').label,'筛选后为空');
  assert.equal(itemResult(it,'失败').label,'失败');
  assert.equal(itemResult({...it,Kind:'弹幕',Segments:5},'完成').label,'平台未返回可见弹幕');
  assert.equal(itemResult({Kind:'评论',Count:0},'完成').label,'本次未保存评论');
  assert.equal(itemResult({...it,Count:18},'完成').label,'完成');
  assert.equal(itemResult({...it,Count:18,Gaps:1},'完成').status,'部分完成');
});

test('详情下载仅提交 BV，连点只发一次，切换视频后不显示旧反馈',async t=>{
  const nodes=new Map(),handlers={};
  function get(id){
    if(!nodes.has(id))nodes.set(id,{classList:{toggle(){}},replaceChildren(){},querySelector:key=>key==='video'?null:get(id+' '+key)});
    return nodes.get(id);
  }
  const stubs={document:{getElementById:get,querySelectorAll:()=>[]},window:{addEventListener:(k,fn)=>handlers[k]=fn},
    location:{hash:'#videos/BV17x411w7KC'},setInterval:()=>0};
  for(const [k,v] of Object.entries(stubs)){
    const old=Object.getOwnPropertyDescriptor(globalThis,k);
    Object.defineProperty(globalThis,k,{value:v,configurable:true});
    t.after(()=>{if(old)Object.defineProperty(globalThis,k,old);else delete globalThis[k];});
  }
  const calls=[];
  const ui=initDownloads((url,opts)=>new Promise((resolve,reject)=>calls.push({url,opts,resolve,reject})),()=>{});
  ui.connect(true);
  const btn=get('dl-detail');
  const first=btn.onclick();await btn.onclick();
  assert.equal(calls.length,1);
  assert.equal(calls[0].url,'/api/downloads/quick');
  assert.deepEqual(JSON.parse(calls[0].opts.body),{BV:'BV17x411w7KC'});
  assert.equal(calls[0].opts.method,'POST');
  assert.equal(location.hash,'#videos/BV17x411w7KC');
  location.hash='#videos/BV17x411w7KD';handlers.hashchange();
  calls[0].resolve({});await first;
  assert.equal(get('dl-feedback').hidden,true);
  const second=btn.onclick();calls[1].reject(Error('请设置 Cookie'));await second;
  assert.match(get('dl-feedback span').textContent,/Cookie/);
  assert.equal(btn.disabled,false);
  const third=btn.onclick();calls[2].resolve({existing:true,status:'已暂停'});await third;
  assert.match(get('dl-feedback span').textContent,/已暂停/);
  const fourth=btn.onclick();
  calls[3].reject(Object.assign(Error('offline'),{transport:true}));await fourth;
  assert.match(get('dl-feedback span').textContent,/结果待确认/);
  const fifth=btn.onclick();
  assert.ok(calls[4].opts.headers['Idempotency-Key']);
  assert.equal(calls[3].opts.headers['Idempotency-Key'],calls[4].opts.headers['Idempotency-Key']);
  calls[4].resolve({id:'queued',volatile:true,stage:'待转入'});await fifth;
  assert.match(get('dl-feedback span').textContent,/已受理，待转入/);
  assert.doesNotMatch(get('dl-feedback span').textContent,/已加入/);
});
