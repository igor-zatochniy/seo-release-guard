'use strict';
const test=require('node:test');
const assert=require('node:assert/strict');
const {publish,render}=require('./comment.cjs');
const {verify,summarize}=require('./gate.cjs');
const summary={Build:'art-1',Code:0,Verdict:'PASSED',Cases:20,Received:20,Verified:true,Blockers:0,Unknown:0};
const ok={job:'success',code:'0',build:'art-1',summary};
const options={pr:7,sha:'head',server:'https://github.com',repo:'org/test',runNumber:3,attempt:1,runID:'100',result:summary};
test('only the verified, identical build is promoted',()=>{
 assert.equal(verify(ok),true);
 for(const change of [{build:'other'},{summary:null},{code:'1'},{code:''},{job:'failure'},{job:'skipped'},{job:'cancelled'}])
  assert.equal(verify({...ok,...change}),false);
 for(const change of [{Verified:false},{Cases:0},{Unknown:1},{Blockers:1},{Code:2},{Received:19},{Verdict:'BLOCKED'}])
  assert.equal(verify({...ok,summary:{...summary,...change}}),false);
});
test('a failed gate cannot execute even a mock deployment',()=>{
 let deployed=0;
 for(const n of ['0','1','2','3']) if(verify({...ok,code:n}))deployed++;
 assert.equal(deployed,1);
});
test('single PR comment, safe bot identity, stale run suppression',async()=>{
 const comments=[{user:{login:'other'},body:'<!-- seo-release-guard:pr -->'}];
 const writes=[];
 const api=async(method,path,body)=>{
  if(path.startsWith('pulls/'))return {head:{sha:'head'}};
  if(method==='GET')return comments;
  writes.push(method);
  comments[1]={...body,id:123,user:{login:'github-actions[bot]'}};
 };
 assert.equal(await publish({...options,api}),'published');
 assert.equal(await publish({...options,api,attempt:2}),'published');
 assert.equal(await publish({...options,api}),'stale');
 assert.equal(await publish({...options,api,runNumber:2}),'stale');
 assert.equal(await publish({...options,api,sha:'obsolete'}),'stale');
 assert.deepEqual(writes,['POST','PATCH']);
});
test('permission errors do not change the release decision',async()=>{
 await assert.rejects(publish({...options,api:async()=>{throw new Error('403')}}),/403/);
 assert.equal(verify(ok),true);
});
test('summary does not forward URL or body content',()=>{
 const data=summarize({...summary,Rows:[{Decision:'block',Rule:'CAN',Case:'@test',URL:'private',Actual:'secret'}]});
 assert.doesNotMatch(render(data,'https://example.org'),/private|secret|@test/);
});
