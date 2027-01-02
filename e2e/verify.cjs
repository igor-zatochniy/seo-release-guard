'use strict';
// Portable end-to-end tests for the compiled CLI, browser evidence and offline report.
const path=require('node:path');
const fs=require('node:fs');
const {spawnSync}=require('node:child_process');
const assert=require('node:assert/strict');
const {pathToFileURL}=require('node:url');
const {chromium}=require('playwright');
const axe=fs.readFileSync(require.resolve('axe-core/axe.min.js'),'utf8');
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
 assert.match(ui.Rows.find(x=>x.Decision==='block').Actual,/^wrong SKU \[evidence [0-9a-f]{24}\]$/);
 demo('incomplete',2,false);
 const mixed=demo('mixed',3,false);
 const collected=JSON.parse(fs.readFileSync(path.join(dir,'mixed','candidate.json')));
 assert.equal(mixed.BaselineReceived,20);
 assert.equal(mixed.Received,Object.values(collected.Pages).filter(f=>f.Status&&!f.Problem).length);
 assert.equal(mixed.CandidateVerified,false);
 await require('./evidence.cjs')(exe,dir);
 const ref=path.join(dir,'partial');
 const replay=['replay','--require-ui','--config',policy,'--baseline',path.join(ref,'baseline.json'),'--snapshot',path.join(ref,'candidate.json')];
 run(1,...replay,'--out',path.join(dir,'replay'));
 run(1,...replay,'--lang','uk','--out',path.join(dir,'uk'));
 assert.equal(fs.readFileSync(path.join(dir,'uk/result.json'),'utf8'),fs.readFileSync(path.join(dir,'replay/result.json'),'utf8'));
 assert.deepEqual(JSON.parse(fs.readFileSync(path.join(dir,'replay/result.json'))).Rows,partial.Rows);
 assert.match(run(0,'explain','--case','sencha-uk-S100','--result',path.join(ref,'result.json')),/SKU-CAN-01/);
 const browser=await chromium.launch({headless:true,executablePath:process.env.GUARD_CHROME||undefined});
 try{
  const page=await browser.newPage({viewport:{width:1440,height:950},reducedMotion:'no-preference'});
  page.setDefaultTimeout(7000);
  const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  page.on('console',m=>{if(m.type()==='error')errors.push(m.text().slice(0,180))});
  page.on('request',r=>{if(/^https?:/.test(r.url()))errors.push('External request: '+r.url())});
  const checks=page.locator('#results>details');
  async function openReport(name,title,symbol){
   await page.goto(pathToFileURL(path.join(dir,name,'report.html')).href);
   await page.evaluate(()=>document.fonts.ready);
   assert.equal(await page.locator('h1').textContent(),title);
   assert.equal(await page.locator('#mark path').count(),1);
   assert.equal(await page.locator('#mark path').getAttribute('class'),symbol);
   assert.ok(await page.evaluate(()=>Array.from(document.fonts).some(f=>f.family==='Inter'&&f.status==='loaded')));
  }
  // Following a link inside the page moves the focus a moment later.
  const focused=id=>page.waitForFunction(id=>document.activeElement.id===id,id);
  async function checkLayout(width){
   await page.setViewportSize({width,height:820});
   // The header is fullest at the top, before the verdict replaces the name.
   await page.evaluate(()=>window.scrollTo({top:0,behavior:'instant'}));
   assert.ok(await page.evaluate(()=>{
    const shield=document.querySelector('.art use[href="#plate"]:not(clipPath use)').getBoundingClientRect();
    const hero=document.querySelector('.hero').getBoundingClientRect();
    return document.documentElement.scrollWidth<=innerWidth && shield.left>hero.left &&
      shield.right<=hero.right && shield.top>=hero.top && shield.bottom<=hero.bottom;
   }),'Clipped report at '+width+'px');
  }
  // Every state stays readable with a screen reader and in both themes.
  async function checkAccess(name){
   for(const theme of ['light','dark']){
    await page.evaluate(theme=>{document.documentElement.dataset.theme=theme},theme);
    await page.evaluate(axe);
    const found=await page.evaluate(()=>axe.run(document,{resultTypes:['violations']}));
    assert.deepEqual(found.violations.map(v=>[v.id,v.nodes[0].target]),[],name+' '+theme);
   }
   await page.evaluate(()=>{document.documentElement.dataset.theme='light'});
  }
  await page.emulateMedia({colorScheme:'dark'});
  await openReport('partial','Release blocked','alert');
  assert.equal(await page.getAttribute('html','data-theme'),'dark');
  assert.equal(await page.getAttribute('#theme','title'),'Use light theme');
  await page.emulateMedia({colorScheme:'light'});
  await openReport('partial','Release blocked','alert');
  // No new violations and still blocked: the banner has to explain why.
  assert.equal(await page.textContent('#lead'),'7 of 8 required fixes are done.');
  assert.equal(await page.textContent('#why'),'Nothing new broke, but one required change is still open. S100: canonical should name the main page.');
  assert.deepEqual([await page.locator('.track i').count(),await page.locator('.track .done').count()],[8,7]);
  assert.match(await page.innerText('.metric.red'),/Blockers\s+1\s+0 new, all known before/);
  assert.match(await page.innerText('.metric.green'),/Required fixes\s+7 \/ 8\s+1 left/);
  await page.evaluate(()=>{copy=text=>{window.copied=text}});
  const task=/^Canonical should name the main page\nstorefront-acceptance · build demo-partial\n[\s\S]*\/uk\/tea\/sencha\/\?sku=S100\n  now: \/uk\/tea\/sencha\/\?sku=S100\n  should be: https:\/\/shop\.example\/uk\/tea\/sencha\/\n\nHow to check: [\s\S]*Rule to pass: SKU-CAN-01\.$/;
  for(const button of ['#copyall','[data-task]','#results .note button']){
   await page.evaluate(()=>{window.copied=''});
   await page.focus(button);
   await page.keyboard.press('Enter');
   assert.match(await page.evaluate(()=>window.copied),task,button);
  }
  await page.focus('.candidate dd button');
  await page.keyboard.press('Enter');
  assert.equal(await page.evaluate(()=>window.copied),'/uk/tea/sencha/?sku=S100');
  await page.evaluate(()=>window.scrollTo(0,0));
  await page.locator('#mini').waitFor({state:'hidden'});
  assert.equal(await page.textContent('#go'),'Review S100');
  await page.click('#go');
  await focused('fix-0');
  await page.evaluate(()=>window.scrollTo(0,document.body.scrollHeight));
  await page.locator('#mini').waitFor();
  assert.match(await page.innerText('#mini'),/Release blocked\s+1 to fix/);
  await page.click('.link');
  assert.match(await page.evaluate(()=>document.activeElement.textContent),/Blocked\/uk\/tea\/sencha\/\?sku=S100/);
  await page.evaluate(()=>window.scrollTo(0,0));
  await page.click('.metric.red');
  assert.equal(await checks.count(),1);
  await focused('checks');
  await openReport('partial','Release blocked','alert');
  assert.equal(await page.locator('.emblem').evaluate(el=>getComputedStyle(el).animationName),'seal-in');
  await page.emulateMedia({reducedMotion:'reduce'});
  assert.equal(await page.locator('.emblem').evaluate(el=>getComputedStyle(el).animationName),'none');
  assert.equal(await page.locator('.metric').first().evaluate(el=>getComputedStyle(el).animationName),'none');
  assert.equal(await checks.count(),50);
  assert.equal(await page.locator('#results>details[open]').count(),1);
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
  assert.ok(await page.evaluate(()=>{
   const top=name=>document.querySelector(name).getBoundingClientRect().top;
   return top('.candidate')<top('.target') && top('.target')<top('.before') && top('.single')<top('.about p');
  }),'A phone shows what to change first');
  await page.reload();
  assert.ok(await page.isHidden('.before details code'));
  await page.click('.before summary');
  assert.ok(await page.isVisible('.before details code'));
  await page.emulateMedia({reducedMotion:'reduce'});
  await checkAccess('partial, phone');
  await page.setViewportSize({width:1440,height:950});
  await openReport('partial','Release blocked','alert');
  assert.ok(await page.isVisible('.before details code'));
  await checkAccess('partial');
  await openReport('fixed','Release passed','tick');
  assert.equal(await page.textContent('#lead'),'8 of 8 required fixes are done.');
  await checkAccess('fixed');
  await page.click('#go');
  await focused('coverage');
  await page.click('[data-rule=SKU-CAN-01]');
  assert.equal(await checks.count(),8);
  await openReport('fixed','Release passed','tick');
  assert.ok(await page.isVisible('#results>details[open] .candidate.good'));
  await page.click('[data-tab=fixed]');
  await page.fill('#q','sencha-uk-S100');
  assert.equal(await checks.count(),1);
  assert.equal(await page.textContent('.candidate code'),'/uk/tea/sencha/');
  assert.equal(await page.textContent('.before mark'),'?sku=S100');
  await openReport('incomplete','Evidence incomplete','pause');
  assert.match(await page.textContent('#why'),/^The sitemap did not open completely\. Restore access/);
  await checkAccess('incomplete');
  await page.click('[data-tab=unknown]');
  assert.ok(await checks.count()>0);
  await checkLayout(320);
  await openReport('mixed','Check failed','cross');
  assert.equal(await page.textContent('#lead'),'The pages came from different builds.');
  await checkAccess('mixed');
  assert.ok(await page.isVisible('#empty'));
  assert.ok(await page.isHidden('.tools'));
  await openReport('replay','Release blocked','alert');
  assert.match(await page.textContent('#proof'),/Diagnostic only/);
  assert.equal(await page.locator('.fixes article').count(),1);
  await openReport('uk','Запуск зупинено','alert');
  assert.equal(await page.evaluate(()=>Array.from(document.fonts).filter(f=>f.family==='Inter'&&f.status==='loaded').length),2);
  assert.match(await page.innerText('.fixes'),/Canonical має вести на основну сторінку[\s\S]*Має бути/);
  assert.equal(await page.textContent('#lead'),'Виконано 7 з 8 обов’язкових правок.');
  await checkAccess('uk');
  await page.click('[data-tab=block]');
  assert.match(await page.innerText('#results'),/Зупиняє запуск[\s\S]*Новий сайт[\s\S]*Має бути[\s\S]*Старий сайт/);
  await page.click('#export');
  const sheet=page.waitForEvent('download');
  await page.click('#csv');
  assert.match(fs.readFileSync(await (await sheet).path(),'utf8'),/^\uFEFF"?Рішення"?;[\s\S]*"зупиняє запуск";/);
  for(const width of [1440,1100,930,768,600,412,320]){
   await checkLayout(width);
   assert.deepEqual(await page.evaluate(()=>Array.from(document.querySelectorAll('button,.badge,.label,.light,.ghost,.mini')).filter(el=>el.clientWidth&&el.scrollWidth>el.clientWidth+1).map(el=>el.textContent.trim())),[]);
  }
  assert.deepEqual(errors,[]);
  console.log('Offline report · four verdicts, next steps, tasks, accessibility, replay, filters, export, Ukrainian, desktop + mobile · OK');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
