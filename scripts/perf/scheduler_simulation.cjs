// 用数据库只读导出的调度字段做虚拟时间压测；不访问 B站或修改原目标。
// 固定配额、自适应和假设限流模型的对照口径见 scripts/perf/README.md。
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

class Heap {
  constructor(rows) { this.rows=[]; for(const row of rows)this.push(row); }
  before(a,b) { return a.next<b.next || (a.next===b.next && a.key<b.key); }
  peek(){return this.rows[0];}
  push(item){const a=this.rows;let i=a.length;a.push(item);while(i>0){const p=(i-1)>>1;if(!this.before(item,a[p]))break;a[i]=a[p];i=p;}a[i]=item;}
  pop(){const a=this.rows,head=a[0],last=a.pop();if(a.length){let i=0;while(i*2+1<a.length){let c=i*2+1;if(c+1<a.length&&this.before(a[c+1],a[c]))c++;if(!this.before(a[c],last))break;a[i]=a[c];i=c;}a[i]=last;}return head;}
}

function transitionOnLimit(state,event,at){
  if(state.event===event)return false;
  state.event=event;state.lastLimit=at;state.limits++;
  state.safeCeiling=Math.max(1,Math.min(state.safeCeiling,state.batch-1));
  state.batch=Math.max(1,Math.floor(state.batch/2));
  state.extraHours=Math.min(9,state.extraHours+1); // 本模型输入为统一基础3h，临时周期最大12h。
  return true;
}

function simulate(source,{adaptive,quota=Infinity,hours=24}){
  const rows=source.filter(t=>t.enabled===1);
  assert(rows.every(t=>t.interval===10800),'This controlled model requires the supplied uniform 3h workload');
  const ref=Math.max(...rows.map(t=>Math.max(t.run||0,t.success||0,t.failureAt||0)));
  const tasks=rows.map(t=>({key:t.kind+':'+t.id,base:t.interval,next:(t.next-ref)/1000,
    success:t.success?(t.success-ref)/1000:null,permanentFailure:t.result!==''&&t.result!=='ok',runs:0}));
  const heap=new Heap(tasks),state={batch:10,extraHours:0,lastLimit:-Infinity,limits:0,event:null,safeCeiling:60};
  let sent=0,ok=0,failed=0,cooldown=0;
  const timeline=[];const end=hours*3600;
  const demand=extra=>Math.ceil(tasks.reduce((s,t)=>s+30/(t.base+extra*3600),0));
  for(let start=0;start<end;start+=30){
    if(start<cooldown)continue;
    if(adaptive&&start>=600&&start%300===0&&start-state.lastLimit>=600){
      const needed=Math.ceil(demand(state.extraHours)*1.15/5)*5;
      if(state.batch<needed)state.batch=Math.min(state.batch+5,needed,state.safeCeiling,60);
      if(state.extraHours>0&&start-state.lastLimit>=1800&&state.batch>=demand(state.extraHours-1))state.extraHours--;
    }
    const batch=state.batch;let accepted=0;
    for(let j=0;j<batch;j++){
      const now=start+j*30/batch;
      if(!heap.peek()||heap.peek().next>now)continue;
      const t=heap.pop();sent++;
      if(accepted>=quota){
        failed++;cooldown=now+120; // 假设平台给出120秒 Retry-After，不代表 B站实测。
        transitionOnLimit(state,'window-'+start,now);
        t.next=cooldown;heap.push(t);break;
      }
      accepted++;t.runs++;
      const finish=now+0.3; // 每目标一个上游调用，虚拟耗时0.3秒；配额<=60时单槽足够。
      if(t.permanentFailure)failed++;else{ok++;t.success=finish;}
      t.next=finish+t.base+state.extraHours*3600;
      heap.push(t);
    }
    if(start%3600===0)timeline.push({hour:start/3600,batch:state.batch,effectiveHours:3+state.extraHours,
      due:tasks.filter(t=>t.next<=start).length,sent,ok,limits:state.limits});
  }
  const normal=tasks.filter(t=>!t.permanentFailure);
  const result={model:adaptive?'adaptive':'fixed_10',hypotheticalQuotaPer30s:Number.isFinite(quota)?quota:null,
    simulatedHours:hours,targets:tasks.length,sent,ok,failed,limitEvents:state.limits,
    finalBatch:state.batch,effectivePeriodHours:3+state.extraHours,dueAtEnd:tasks.filter(t=>t.next<=end).length,
    notExecuted:tasks.filter(t=>!t.runs).length,
    staleAgainstConfigured3h:normal.filter(t=>t.success===null||end-t.success>23400).length,
    maxNormalSuccessAgeHours:Math.max(...normal.map(t=>(end-(t.success??0))/3600)),
    timeline};
  assert.equal(tasks.length,heap.rows.length,'No task may be lost');
  return result;
}

function main(){
  const args=process.argv.slice(2),options={};
  for(let i=0;i<args.length;i+=2){if(!['--targets','--out'].includes(args[i])||!args[i+1])throw Error('Use --targets JSON --out JSON');options[args[i]]=args[i+1];}
  if(!options['--targets']||!options['--out'])throw Error('Use --targets JSON --out JSON');
  const rows=JSON.parse(fs.readFileSync(options['--targets'],'utf8'));
  const sourceBytes=JSON.stringify(rows);
  const results=[simulate(rows,{adaptive:false}),simulate(rows,{adaptive:true}),simulate(rows,{adaptive:true,quota:30})];
  assert.equal(JSON.stringify(rows),sourceBytes,'Source data must remain unchanged');
  assert(results[0].staleAgainstConfigured3h>0,'Fixed batch must reproduce stale data');
  assert.equal(results[1].staleAgainstConfigured3h,0,'Sufficient model capacity must eliminate stale normal targets');
  assert.equal(results[1].effectivePeriodHours,3);
  assert(results[2].limitEvents>0&&results[2].effectivePeriodHours>3&&results[2].effectivePeriodHours<=12);
  const state={batch:40,extraHours:0,event:null,lastLimit:0,limits:0,safeCeiling:60};
  transitionOnLimit(state,'same',0);transitionOnLimit(state,'same',1);
  assert.equal(state.batch,20);assert.equal(state.extraHours,1,'One episode must only degrade once');
  for(let i=0;i<20;i++)transitionOnLimit(state,'new-'+i,i+2);
  assert.equal(state.extraHours,9);assert.equal(state.batch,1);
  const output={version:'scheduler-simulation/v1',source:options['--targets'],assumptions:[
    'Virtual 24h, actual supplied target scheduling fields, fixed 0.3s synthetic service time',
    'Permanent per-target failures remain failures; no real upstream calls',
    'A model quota of 30/30s and 120s pause is hypothetical, never evidence of Bilibili behavior',
    'This is a policy experiment, not the production scheduler implementation or its acceptance proof'],results,checks:'passed'};
  fs.mkdirSync(path.dirname(options['--out']),{recursive:true});fs.writeFileSync(options['--out'],JSON.stringify(output,null,2)+'\n');
  console.log(JSON.stringify({...output,results:results.map(({timeline,...r})=>r)},null,2));
}
if(require.main===module)main();
module.exports={simulate,transitionOnLimit};
