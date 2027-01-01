'use strict';
// Local HTTP fixtures keep the Go collector and the real browser adapter
// in the same test. Do not use spawnSync while servicing their requests.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const {promisify} = require('node:util');
const execFile = promisify(require('node:child_process').execFile);
const {verify,summarize} = require('../integration/gate.cjs');

async function storefront(build,price,wrongBuild,redirect) {
  const server = http.createServer((req,res)=>{
    const browser = req.headers['sec-fetch-dest'] === 'document';
    if (browser && wrongBuild) res.statusCode = 503;
    res.setHeader('X-Build',browser && wrongBuild ? 'other' : build);
    if(req.url==='/robots.txt') {
      res.setHeader('Content-Type','text/plain');
      res.end('User-agent: *\nAllow: /\n');
      return;
    }
    if(browser && redirect?.startsWith('client-') && req.url!=='/landing') {
      res.setHeader('Content-Type','text/html; charset=utf-8');
      res.end('<html><body><script>setTimeout(()=>location.replace("/landing"),100)</script></body></html>');
      return;
    }
    if(browser && redirect && req.url!=='/landing') {
      const first = req.url==='/v?sku=ABC';
      if(first && redirect==='missing') res.removeHeader('X-Build');
      if(!first && redirect==='mixed') res.setHeader('X-Build','other');
      res.writeHead(302, {Location:first?'/intermediate':'/landing'});
      res.end();
      return;
    }
    res.setHeader('Content-Type','text/html; charset=utf-8');
    if(browser && redirect==='client-mixed') res.setHeader('X-Build','other');
    if(browser && redirect==='client-missing') res.removeHeader('X-Build');
    if(browser && redirect==='client-error') res.statusCode=503;
    // A storefront can restore the requested URL after navigation. The
    // final DOM and address alone cannot prove that every hop matched.
    const restored = redirect==='client-wrong-url' ? '/v?sku=OTHER' : '/v?sku=ABC';
    const restore = browser && redirect ? '<script>history.replaceState(null,"","'+restored+'")</script>' : '';
    res.end('<html><body>'+restore+'<div data-selected-sku="ABC" data-price="'+price+
      '" data-currency="USD">ABC</div></body></html>');
  });
  await new Promise((resolve,reject)=>{
    server.once('error',reject);
    server.listen(0,'127.0.0.1',resolve);
  });
  return server;
}

module.exports = async function verifyBrowserEvidence(exe,root) {
  const origin = srv => 'http://127.0.0.1:'+srv.address().port;
  const read = (dir,name) => JSON.parse(fs.readFileSync(path.join(dir,name+'.json'),'utf8'));
  const dir = path.join(root,'browser-evidence');
  fs.mkdirSync(dir,{recursive:true});
  const live = await storefront('live','13.00',false);
  async function run(name,price,expected,{waiver,wrongBuild=false,redirect,url='/v?sku=ABC'}={}) {
    const out = path.join(dir,name);
    const config = path.join(dir,name+'.yaml');
    fs.writeFileSync(path.join(dir,name+'.csv'),
      'id,role,path,status,parent,redirect,locale,group,product,sku,price,currency,marker\n'+
      'p,variant,'+url+',200,,,,,product,ABC,12.00,USD,\n');
    const yaml = ['version: 1','profile: browser-evidence','inventory: '+name+'.csv',
      'required_cases: 1','public_origin: https://shop.example','build_header: X-Build',
      'rules:','  - {id: HTTP, check: http}',
      '  - {id: PRICE, check: variant_ui, expect: selected, mode: no_regression}'];
    if(waiver) yaml.push('exceptions:',
      '  - {rule: PRICE, case: p, owner: qa, ticket: T1, until: "2099-12-31", reason: reviewed, actual: '+JSON.stringify(waiver)+'}');
    fs.writeFileSync(config,yaml.join('\n')+'\n');
    const next = await storefront('next',price,wrongBuild,redirect);
    try {
      const args = ['check','--local','--config',config,'--production',origin(live),
        '--candidate',origin(next),'--baseline-build','live','--build','next','--out',out,
        '--rps','500','--browser-script',path.join(__dirname,'variants.cjs')];
      if(waiver) args.push('--require-ui');
      let code=0;
      try { await execFile(exe,args,{timeout:90000,windowsHide:true}); }
      catch(err) { if(!Number.isInteger(err.code)) throw err; code=err.code; }
      assert.equal(code,expected,name);
      const r = read(out,'result');
      assert.equal(r.Code,expected);
      assert.equal(verify({job:'success',code:String(code),build:'next',baselineBuild:'live',summary:summarize(r)}),expected===0);
      if(expected===3) {
        assert.equal(r.Reason,'browser received a different build');
        assert.equal(r.CandidateVerified,false);
        assert.equal(read(out,'candidate').Verified,false);
        assert.equal(r.BaselineVerified,true);
        assert.deepEqual([r.BaselineReceived,r.Received],[1,1]);
      } else {
        assert.doesNotMatch(JSON.stringify([read(out,'candidate'),read(out,'baseline'),r]),/13\.00|99\.00/);
        return r.Rows.find(row=>row.Rule==='PRICE');
      }
    } finally {next.close();}
  }
  try {
    const existing = await run('existing','13.00',0);
    assert.equal(existing.Change,'existing');
    assert.match(existing.Actual,/^wrong price \[evidence [0-9a-f]{24}\]$/);
    assert.equal(existing.Before,existing.Actual);
    const changed = await run('changed','99.00',1);
    assert.equal(changed.Change,'regression');
    assert.notEqual(changed.Actual,existing.Actual);
    const waiver = existing.Actual;
    assert.equal((await run('same-waived','13.00',0,{waiver})).Decision,'waived');
    assert.equal((await run('changed-waived','99.00',1,{waiver})).Decision,'block');
    await run('wrong-build','12.00',3,{wrongBuild:true});
    await run('verified-redirects','12.00',0,{redirect:'verified'});
    await run('missing-redirect-build','12.00',3,{redirect:'missing'});
    await run('mixed-redirect-build','12.00',3,{redirect:'mixed'});
    await run('client-verified','12.00',0,{redirect:'client-verified'});
    await run('client-mixed','12.00',3,{redirect:'client-mixed'});
    await run('client-missing','12.00',3,{redirect:'client-missing'});
    await run('client-error','12.00',2,{redirect:'client-error'});
    const wrong = await run('client-wrong-url','12.00',1,{redirect:'client-wrong-url'});
    assert.match(wrong.Actual,/^wrong URL /);
    const quote = await run('browser-escaping','12.00',0,{url:"/v?sku=ABC&style=men's"});
    assert.equal(quote.Actual,'selected');
    console.log('Browser URLs, prices, waivers and build headers across navigations · OK');
  } finally {live.close();}
};
