// 图表按真实日采样绘制；缺口不得连线，未知值不当成零。
const {test}=require('node:test');
const assert=require('node:assert/strict');
const {points,segments}=require('./assets/overview.js');
test('保留有效零值，排除未知、负数与非有限值，稳定排序且不改写输入',()=>{
 const input=[{at:3,value:8},{at:2,value:null},{at:1,value:0},{at:4,value:-1},{at:5,value:Infinity}];
 assert.deepEqual(points(input),[{at:1,value:0},{at:3,value:8}]);assert.equal(input[0].at,3);assert.deepEqual(points(null),[]);
});
test('相邻 UTC 日连线，跨日缺口分段，单点保留',()=>{
 const data=[{at:0,value:1},{at:86400000,value:2},{at:3*86400000,value:4}];
 assert.deepEqual(segments(data),[data.slice(0,2),data.slice(2)]);assert.deepEqual(segments([]),[]);
});
