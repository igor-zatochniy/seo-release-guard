'use strict';
const fs = require('node:fs');
function verify({job,code,build,baselineBuild,summary}) {
  if (job !== 'success' || code !== '0' || !summary ||
      typeof build !== 'string' || !build || typeof baselineBuild !== 'string' || !baselineBuild) return false;
  return summary.Verified === true && summary.BaselineVerified === true &&
    summary.CandidateVerified === true && summary.BaselineBuild === baselineBuild &&
    summary.Verdict === 'PASSED' && summary.BaselineReceived === summary.Cases &&
    summary.Build === build && summary.Code === 0 && summary.Unknown === 0 &&
    summary.Blockers === 0 && Number.isSafeInteger(summary.Cases) &&
    summary.Cases > 0 && summary.Cases === summary.Received;
}
function summarize(data) {
 const {Code,Verdict,Verified,Build,Unknown,Blockers,Cases,Received,Warnings,Fixed}=data;
 const {BaselineBuild,BaselineVerified,CandidateVerified,BaselineReceived}=data;
 const Rows=(data.Rows||[]).filter(row=>['block','unknown'].includes(row.Decision)).slice(0,8)
   .map(({Rule,Case,Decision})=>({Rule,Case,Decision}));
 return {Code,Verdict,Verified,Build,Unknown,Blockers,Cases,Received,Warnings,Fixed,Rows,
   BaselineBuild,BaselineVerified,CandidateVerified,BaselineReceived};
}
module.exports={verify,summarize};
if(require.main===module){
 const env=process.env;
 if(process.argv[2]==='summary'){
   const result=summarize(JSON.parse(fs.readFileSync(process.argv[3],'utf8')));
   fs.appendFileSync(env.GITHUB_OUTPUT,'summary='+JSON.stringify(result)+'\n');
 } else {
   const valid=verify({job:env.SCAN_RESULT,code:env.EXIT_CODE,build:env.EXPECTED_BUILD,
     baselineBuild:env.EXPECTED_BASELINE_BUILD,summary:JSON.parse(env.GUARD_SUMMARY||'{}')});
   if(!valid){console.error('No matching, verified SEO approval.');process.exitCode=1}
 }
}
