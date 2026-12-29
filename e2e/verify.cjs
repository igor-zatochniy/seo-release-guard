'use strict';
// Portable end-to-end tests for the compiled CLI, browser evidence and offline report.
const path=require('node:path');
const fs=require('node:fs');
const {spawnSync}=require('node:child_process');
const assert=require('node:assert/strict');
const {pathToFileURL}=require('node:url');
const {chromium}=require('playwright');
const {verify,summarize}=require('../integration/gate.cjs');
const exe=path.resolve(process.argv[2]||'bin/seo-guard');
const dir=path.resolve(process.argv[3]||'out/e2e');
const strict=['--require-ui','--browser-script',path.resolve(__dirname,'variants.cjs')];
function run(expected,...args){
 const result=spawnSync(exe,args,{encoding:'utf8',timeout:120000});
 assert.equal(result.status,expected,JSON.stringify({actual:result.status,error:result.error,stdout:result.stdout,stderr:result.stderr}));
 return result.stdout;
}
function demo(scenario,code,ui=true){
 const out=path.join(dir,scenario);
 run(code,'demo','--scenario',scenario,'--out',out,...(ui?strict:[]));
 const data=JSON.parse(fs.readFileSync(path.join(out,'result.json')));
 assert.equal(data.Code,code);
 const baselineBuild=scenario==='rollback'?'demo-fixed':'demo-unchanged';
 assert.equal(verify({job:'success',code:String(code),build:'demo-'+scenario,baselineBuild,summary:summarize(data)}),code===0);
 console.log(scenario,data.Verdict,data.Blockers+' blockers',data.Fixed+' fixed');
 return data;
}
(async()=>{
 const policy=path.join(__dirname,'../examples/storefront/guard.yaml');
 run(0,'validate','--config',policy);
 assert.equal(JSON.parse(run(0,'plan','--config',policy)).Pages.length,20);
 assert.equal(demo('unchanged',1,false).Blockers,8);
 const partial=demo('partial',1);
 assert.equal(partial.Fixed,7);assert.equal(partial.Blockers,1);
 assert.equal(partial.Warnings,0);
 const pass=demo('fixed',0);assert.equal(pass.Fixed,8);assert.equal(pass.Warnings,0);
 assert.equal(demo('rollback',1,false).Regressions,1);
 const ui=demo('wrong-weight',1);
 assert.equal(ui.Rows.find(x=>x.Decision==='block').Actual,'wrong SKU');
 demo('incomplete',2,false);demo('mixed',3,false);
 const ref=path.join(dir,'partial');
 run(1,'replay','--require-ui','--config',policy,'--baseline',path.join(ref,'baseline.json'),'--snapshot',path.join(ref,'candidate.json'),'--out',path.join(dir,'replay'));
 assert.deepEqual(JSON.parse(fs.readFileSync(path.join(dir,'replay/result.json'))).Rows,partial.Rows);
 assert.match(run(0,'explain','--case','sencha-uk-S100','--result',path.join(ref,'result.json')),/SKU-CAN-01/);
 const browser=await chromium.launch({headless:true,executablePath:process.env.GUARD_CHROME||undefined});
 try{
  const page=await browser.newPage({viewport:{width:1440,height:950}});
  const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  await page.goto(pathToFileURL(path.join(ref,'report.html')).href);
  await page.locator('details').first().click({timeout:5000});
  await page.selectOption('#decision','block');
  assert.equal(await page.locator('details').count(),1);
  await page.locator('details').first().click();
  assert.match(await page.locator('details[open]').innerText(),/https:\/\/shop.example\/uk\/tea\/sencha\//);
  await page.screenshot({path:path.join(dir,'desktop.png'),fullPage:true});
  await page.click('#reset');await page.click('#next');await page.click('#prev');
  await page.fill('#q','sku=s100');assert.ok(await page.locator('details').count()>=2);
  await page.setViewportSize({width:375,height:820});
  await page.selectOption('#decision','block');await page.locator('summary').first().click();
  await page.screenshot({path:path.join(dir,'mobile.png'),fullPage:true});
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
  assert.deepEqual(errors,[]);
  console.log('Browser report · desktop + mobile · OK');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
