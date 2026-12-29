'use strict';
// Runs in the publisher job only. It never executes code from the pull request.
const { readFileSync } = require('node:fs');
const marker = '<!-- seo-release-guard:pr -->';
function render(input, url) {
  const statuses = ['PASSED','BLOCKED','INCONCLUSIVE','ERROR'];
  const verdict = statuses.includes(input.Verdict) ? input.Verdict : 'ERROR';
  const num = value => Number.isSafeInteger(value) && value >= 0 ? value : 0;
  const safe = s => String(s || '').replace(/[^a-z0-9_.-]/gi, '').slice(0,100);
  const rows = Array.isArray(input.Rows) ? input.Rows : [];
  const lines = rows.filter(x => x.Decision === 'block'||x.Decision === 'unknown').slice(0,8)
    .map(x => '- **'+safe(x.Rule)+'** · `'+safe(x.Case)+'` · '+safe(x.Decision));
  return [marker,'## SEO Release Guard · '+verdict,'',
    '**'+num(input.BaselineReceived)+' / '+num(input.Cases)+'** production responses · '+
    '**'+num(input.Received)+' / '+num(input.Cases)+'** candidate responses · '+
    num(input.Blockers)+' blockers · '+num(input.Unknown)+' unverified · '+
    num(input.Fixed)+' fixed · '+num(input.Warnings)+' warnings','',
    ...lines,'','[Open run and download the URL report]('+url+')'].join('\n');
}
async function publish({api, pr, sha, runID, runNumber, attempt, server, repo, result}) {
  if (!Number.isSafeInteger(pr) || pr < 1 || !sha) throw new Error('Missing pull request identity');
  if (!Number.isSafeInteger(runNumber)||!Number.isSafeInteger(attempt)) throw new Error('Invalid run order');
  const current = async () => (await api('GET','pulls/'+pr)).head.sha === sha;
  if (!await current()) return 'stale';
  let match;
  for (let page=1; page<=50; page++) {
    const comments=await api('GET','issues/'+pr+'/comments?per_page=100&page='+page);
    match=comments.find(c => c.user?.login==='github-actions[bot]' && c.body?.startsWith(marker));
    if (match||comments.length<100) break;
    if (page===50) throw new Error('Comment lookup exceeded page budget');
  }
  const prev=match?.body.match(/<!-- order:(\d+):(\d+) -->/);
  if(prev && (+prev[1]>runNumber||(+prev[1]===runNumber && +prev[2]>attempt)))return 'stale';
  const body=render(result,server+'/'+repo+'/actions/runs/'+runID)+'\n<!-- order:'+runNumber+':'+attempt+' -->';
  if (!await current()) return 'stale';
  if(match) await api('PATCH','issues/comments/'+match.id,{body});
  else await api('POST','issues/'+pr+'/comments',{body});
  return 'published';
}
module.exports={publish,render};
if(require.main===module){
 const env=process.env;
 const event=JSON.parse(readFileSync(env.GITHUB_EVENT_PATH,'utf8'));
 const repo=env.GITHUB_REPOSITORY;
 const result=JSON.parse(env.GUARD_SUMMARY||'{}');
 if(env.DECISION!=='success' && result.Verdict==='PASSED')result.Verdict='ERROR';
 const api=async(method,route,body)=>{
  const response=await fetch(env.GITHUB_API_URL+'/repos/'+repo+'/'+route,{
    method,headers:{'Accept':'application/vnd.github+json','Authorization':'Bearer '+env.GH_TOKEN,'Content-Type':'application/json'},
    redirect:'error',body:body&&JSON.stringify(body)
  });
  if(!response.ok)throw new Error('GitHub response '+response.status);
  return response.json();
 };
 publish({api,pr:event.pull_request.number,sha:event.pull_request.head.sha,repo,result,
  runID:env.GITHUB_RUN_ID,runNumber:Number(env.GITHUB_RUN_NUMBER),attempt:Number(env.GITHUB_RUN_ATTEMPT),server:env.GITHUB_SERVER_URL})
 .then(console.log).catch(e=>{console.error(e.message);process.exitCode=1});
}
