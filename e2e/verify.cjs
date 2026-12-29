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
  page.setDefaultTimeout(7000);
  const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  page.on('console',m=>{if(m.type()==='error')errors.push(m.text().slice(0,180))});
  page.on('request',r=>{if(/^https?:/.test(r.url()))errors.push('External request: '+r.url())});
  const checks=page.locator('#results details');
  async function openReport(name,title,symbol){
   await page.goto(pathToFileURL(path.join(dir,name,'report.html')).href);
   await page.evaluate(()=>document.fonts.ready);
   assert.equal(await page.locator('h1').textContent(),title);
   assert.equal(await page.locator('#mark path').count(),1);
   assert.equal(await page.locator('#mark path').getAttribute('class'),symbol);
   assert.ok(await page.evaluate(()=>Array.from(document.fonts).some(f=>f.family==='Inter'&&f.status==='loaded')));
  }
  async function checkLayout(width){
   await page.setViewportSize({width,height:820});
   assert.ok(await page.evaluate(()=>{
    const shield=document.querySelector('.art use[href="#plate"]:not(clipPath use)').getBoundingClientRect();
    const hero=document.querySelector('.hero').getBoundingClientRect();
    return document.documentElement.scrollWidth<=innerWidth && shield.left>hero.left &&
      shield.right<=hero.right && shield.top>=hero.top && shield.bottom<=hero.bottom;
   }),'Clipped report at '+width+'px');
  }
  await openReport('partial','Release blocked','alert');
  assert.equal(await checks.count(),50);
  assert.equal(await page.locator('#results details[open]').count(),1);
  await page.click('[data-tab=block]');
  assert.equal(await checks.count(),1);
  assert.match(await checks.first().innerText(),/https:\/\/shop.example\/uk\/tea\/sencha\//);
  assert.match(await page.locator('.candidate.bad').innerText(),/sku=S100/);
  assert.equal(await page.textContent('.candidate mark'),'?sku=S100');
  await page.screenshot({path:path.join(dir,'desktop.png'),fullPage:true});
  await page.click('#export');
  const download=page.waitForEvent('download');
  await page.click('#csv');
  const csv=fs.readFileSync(await (await download).path(),'utf8');
  assert.equal(csv.trim().split('\r\n').length,2);
  assert.match(csv,/"block","\/uk\/tea\/sencha\/\?sku=S100"/);
  assert.equal(await page.evaluate(()=>csvCell(' =A1+"value"')), '"\' =A1+""value"""');
  await page.click('[data-tab=all]');
  await page.click('#next');
  assert.match(await page.innerText('#count'),/^51–100 /);
  await page.click('#prev');
  assert.ok(await page.isDisabled('#prev'));
  await page.click('[data-tab=fixed]');
  assert.equal(await checks.count(),partial.Fixed);
  await checks.first().locator('summary').click();
  await checks.first().locator('.candidate.good').waitFor();
  await page.click('[data-tab=all]');
  await page.keyboard.press('/');
  assert.ok(await page.evaluate(()=>document.activeElement.id==='q'));
  await page.fill('#q','sku=s100');
  assert.ok(await checks.count()>=2);
  await page.click('#filter');
  await page.selectOption('#rules','SKU-CAN-01');
  await page.selectOption('#decision','block');
  await page.click('#apply');
  assert.equal(await checks.count(),1);
  assert.equal(await page.locator('#active button').count(),2);
  await page.click('#filter');
  await page.click('#reset');
  assert.equal(await checks.count(),50);
  await page.fill('#q','no-such-check');
  assert.ok(await page.isVisible('#empty'));
  assert.ok(await page.isDisabled('#csv'));
  await page.click('#clear');
  await page.click('#info');
  assert.equal(await page.textContent('#hash'),partial.PlanHash);
  await page.keyboard.press('Escape');
  assert.ok(await page.isHidden('#run'));
  await page.click('#theme');
  assert.equal(await page.getAttribute('html','data-theme'),'dark');
  await page.click('#theme');
  await page.click('[data-tab=block]');
  for(const width of [1440,1024,930,768,600,412,320,375])await checkLayout(width);
  await page.click('#filter');
  assert.ok(await page.locator('#filters').evaluate(el=>el.getBoundingClientRect().bottom<=innerHeight));
  await page.keyboard.press('Escape');
  assert.ok(await page.isHidden('#filters'));
  await page.evaluate(()=>window.scrollTo(0,0));
  await page.screenshot({path:path.join(dir,'mobile.png'),fullPage:true});
  await openReport('fixed','Release passed','tick');
  assert.ok(await page.isVisible('#results details[open] .candidate.good'));
  await page.click('[data-tab=fixed]');
  await page.fill('#q','sencha-uk-S100');
  assert.equal(await checks.count(),1);
  assert.equal(await page.textContent('.candidate code'),'/uk/tea/sencha/');
  assert.equal(await page.textContent('.before mark'),'?sku=S100');
  await openReport('incomplete','Evidence incomplete','pause');
  await page.click('[data-tab=unknown]');
  assert.ok(await checks.count()>0);
  await checkLayout(320);
  await openReport('mixed','Check failed','cross');
  assert.ok(await page.isVisible('#empty'));
  assert.ok(await page.isHidden('.tools'));
  await openReport('replay','Release blocked','alert');
  assert.match(await page.textContent('#proof'),/Diagnostic only/);
  assert.deepEqual(errors,[]);
  console.log('Offline report · four verdicts, replay, filters, export, desktop + mobile · OK');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
