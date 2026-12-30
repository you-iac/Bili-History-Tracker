// 原生趋势图的数据边界测试，运行 node --test internal/admin/chart_test.cjs。
const test=require('node:test');
const assert=require('node:assert/strict');
const {segments,summary,selectedSeries,validSeries}=require('./assets/app.js');
const {timeline,backlogPath,formatDuration}=require('./assets/collection.js');
const day=86400000;
test('拒绝损坏的指标窗口，保留上次成功图表',()=>{
 for(const points of [null,[null],[{at:day,value:-1}],[{at:1e17,value:1}],[{at:day,value:2},{at:day,value:0}]]){
  assert.equal(validSeries({points}),false);
 }
 assert.equal(validSeries({points:[]}),true);
 assert.equal(validSeries({points:[{at:day,value:0}]}),true);
});
test('切换评论只使用评论采样并保留独立截断，旧服务不回退播放',()=>{
 const data={points:[{at:day,value:42}],comments:{points:[{at:2*day,value:0}],truncated:true}};
 assert.equal(selectedSeries(data,'views'),data);
 assert.equal(selectedSeries(data,'comments'),data.comments);
 assert.deepEqual(selectedSeries({points:data.points},'comments').points,[]);
});
test('调度统计在真实时间轴保留间隔，积压为零时仍绘制',()=>{
 const first={at:30000,success:0,failure:0,backlog:0};
 const partial={at:90000,success:2,failure:1,backlog:5};
 const points=timeline({from:0,now:105000,bucket_ms:30000,points:[first,partial]});
 assert.deepEqual(points,[null,first,null,partial]);
 assert.equal(backlogPath(points,i=>i,v=>v).trim(),'M1 0  M3 5');
});
test('缺失日切断曲线，不生成零值或跨缺口连线',()=>{
 const points=[{at:day,value:100},{at:2*day,value:120},{at:5*day,value:180}];
 assert.deepEqual(segments(points).map(group=>group.length),[2,1]);assert.equal(points.length,3);
});
test('空数据和单点不伪造增长',()=>{
 assert.equal(summary([]).delta,null);assert.equal(summary([{at:day,value:50}]).delta,null);
});
test('真实回落显示为负值，零增长仍是有效增量',()=>{
 assert.equal(summary([{at:day,value:120},{at:2*day,value:100}]).delta,-20);
 assert.equal(summary([{at:day,value:0},{at:2*day,value:0}]).delta,0);
});
test('成功耗时按毫秒、秒、分钟展示，缺失不伪造',()=>{
  assert.equal(formatDuration(0),'0 毫秒');
  assert.equal(formatDuration(850),'850 毫秒');
  assert.equal(formatDuration(1250),'1.3 秒');
  assert.equal(formatDuration(65000),'1 分 5 秒');
  assert.equal(formatDuration(Number.NaN),'—');
});
