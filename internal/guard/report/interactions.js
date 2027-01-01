'use strict';
const byId = id => document.getElementById(id);
const make = (tag, text, cls) => {
  const item = document.createElement(tag);
  if (text !== undefined) item.textContent = text;
  if (cls) item.className = cls;
  return item;
};
const icon = name => {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  const use = document.createElementNS(ns, 'use');
  svg.setAttribute('class','ic');
  svg.setAttribute('aria-hidden','true');
  use.setAttribute('href','#i-' + name);
  svg.append(use);
  return svg;
};

// The artwork is local, resolution independent and never encodes scan metrics.
for (let i = 0; i < 36; i++) {
  const path = document.createElementNS('http://www.w3.org/2000/svg','path');
  path.setAttribute('d','M-2 '+(110+i*3.3)+' C 185 '+(5+i*4.9)+' 232 '+(330-i*6.5)+' 405 '+(136+i*1.3)+' S 612 '+(155-i*4.9)+' 690 '+(34+i*3.6));
  path.setAttribute('opacity', i%9===0 ? .95 : .48);
  byId('waves').append(path);
}
const names = {
  http:'HTTP status', canonical:'Canonical', robots:'Robots.txt', indexing:'Indexability',
  sitemap:'XML sitemap', links:'Internal links', hreflang:'Hreflang', product:'Product schema',
  marker:'Page identity', variant_ui:'Variant selection'
};
const hints = {
  canonical:'Use exactly one server-rendered canonical in the page head. Check the HTTP Link header and the target page.',
  robots:'Check Googlebot access to this path and its query string in robots.txt.',
  http:'Check the initial HTTP status and the destination of the first redirect.',
  indexing:'Compare the robots meta tag with the X-Robots-Tag response header.',
  sitemap:'Inspect the sitemap index and its child files. Confirm the exact URL and look for incomplete responses.',
  links:'Link to the parent product page instead of a URL with a SKU parameter.',
  hreflang:'Verify each language target and its return link on the corresponding page.',
  product:'Check the main product ID, selected SKU and product group in the JSON-LD.',
  variant_ui:'Confirm that the selected variant, price and currency match the catalog.',
  marker:'Verify the page marker and check for an unexpected login screen or fallback template.'
};
const decisions = {
  pass:['Passed','circle'], block:['Blocked','stop'], unknown:['Unverified','question'],
  warning:['Warning','warning'], waived:['Waived','verified'], skip:['Skipped','minus'],
  deferred:['After release','clock']
};
const plural = (n,word) => n+' '+word+(n === 1?'':'s');
const capitalize = text => text.charAt(0).toUpperCase() + text.slice(1);
const topRow = data[0];
const selfCanonical = row => row && row.Check==='canonical' && row.Role==='variant' &&
  row.Actual===row.URL && !row.Expected.endsWith(row.Actual) && row.State==='fail';
function reason() {
  if (report.code === 3) return capitalize(report.reason)+'.';
  if (report.code === 2) {
    if (report.reason !== 'missing mandatory evidence') return capitalize(report.reason)+'.';
    return plural(report.unknown,'required check')+' could not be verified. Review the missing evidence.';
  }
  if (report.code === 0 && report.closed) return 'No blockers on closed staging. Repeat the check on the live site right after the release.';
  if (report.code === 1 && !report.verified) return plural(report.blockers,'critical check')+' failed. Fix the blocking checks before the release.';
  // Without build IDs there is no approval to miss, only a comparison of two sites.
  if (!report.verified && (report.build || report.baseline)) return 'Diagnostic result only. Release approval requires two verified builds.';
  if (report.code === 0) return 'All required checks passed.'+
    (report.fixed ? ' '+plural(report.fixed,'previous issue')+' resolved.' : '')+
    (report.warnings ? ' '+plural(report.warnings,'advisory finding')+' to review.' : '');
  if (report.blockers === 1 && selfCanonical(topRow)) return 'One variant still points to itself instead of its parent product.';
  return plural(report.blockers,'critical check')+' failed. Review the blocking checks before deployment.';
}
byId('reason').textContent=reason();
const timestamp=document.querySelector('time');
const date=new Date(timestamp.dateTime);
if (!Number.isNaN(+date)) {
  timestamp.title=timestamp.dateTime;
  timestamp.querySelector('span').textContent =
    new Intl.DateTimeFormat('en-US',{month:'short',day:'numeric',year:'numeric',timeZone:'UTC'}).format(date)+
    '  ·  '+date.toISOString().slice(11,16)+' UTC';
}
document.querySelectorAll('.metric strong,.tabs span').forEach(item=>{
  if(item.textContent.trim()==='0') item.classList.add('zero');
});

const panels={export:'downloads',filter:'filters'};
function closeMenus(except) {
  for (const [button,id] of Object.entries(panels)) {
    if (button===except) continue;
    byId(id).hidden=true;
    byId(button).setAttribute('aria-expanded','false');
  }
}
for (const [button,id] of Object.entries(panels)) {
  byId(button).onclick=()=>{
    closeMenus(button);
    const panel=byId(id);
    panel.hidden=!panel.hidden;
    byId(button).setAttribute('aria-expanded',String(!panel.hidden));
    if (!panel.hidden) {
      panel.scrollTop=0;
      panel.scrollIntoView({block:'nearest'});
      panel.querySelector('button:not(:disabled),select').focus({preventScroll:true});
    }
  };
}
function dismissMenus(event) {
  if(!event.target.closest('.popover,#filter,#export')) closeMenus();
}
document.addEventListener('click',dismissMenus);
document.addEventListener('focusin',dismissMenus);
document.addEventListener('keydown',event=>{
  if(byId('run').open) return;
  if(event.key==='Escape'){
    for(const [button,id] of Object.entries(panels)) {
      if(!byId(id).hidden) byId(button).focus();
    }
    closeMenus();
  }
  if(event.key==='/' && !event.altKey && !event.metaKey && !event.ctrlKey && !event.target.matches('input,select,textarea')) {
    event.preventDefault();
    closeMenus();
    byId('q').focus();
  }
});
byId('theme').onclick=()=>{
  const dark=document.documentElement.dataset.theme!=='dark';
  document.documentElement.dataset.theme=dark?'dark':'light';
  const name=dark?'Use light theme':'Use dark theme';
  byId('theme').title=name;
  byId('theme').setAttribute('aria-label',name);
};
byId('info').onclick=()=>byId('run').showModal();
byId('close').onclick=()=>byId('run').close();
byId('run').onclick=event=>{
  if(event.target!==byId('run')) return;
  const r=event.target.getBoundingClientRect();
  if(event.clientX<r.left||event.clientX>r.right||event.clientY<r.top||event.clientY>r.bottom) event.target.close();
};
let toastTimer;
function toast(message) {
  const n=byId('toast');
  n.textContent=message;
  n.hidden=false;
  clearTimeout(toastTimer);
  toastTimer=setTimeout(()=>{n.hidden=true},2100);
}
async function copy(text,button) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const temp=make('textarea');
    temp.value=text;
    (byId('run').open?byId('run'):document.body).append(temp);
    temp.select();
    let ok=false;
    try {ok=document.execCommand('copy')} finally {temp.remove()}
    if(!ok) {window.prompt('Copy this value',text);return}
  }
  if(button){
    button.replaceChildren(icon('check'));
    button.setAttribute('aria-label','Copied');
    setTimeout(()=>{button.replaceChildren(icon('copy'));button.setAttribute('aria-label',button.title)},1800);
  }
  if(!byId('run').open) toast('Copied to clipboard');
}
byId('copyhash').title='Copy plan hash';
byId('copyhash').onclick=()=>copy(byId('hash').textContent,byId('copyhash'));

function valueBox(label,text,kind,symbol,highlightQuery=false) {
  const box=make('div',undefined,'value '+kind);
  const dt=make('dt');
  dt.append(icon(symbol),label);
  const dd=make('dd');
  const code=make('code',text || 'Unavailable');
  if(highlightQuery && text.includes('?')){
    const start=text.indexOf('?');
    code.textContent=text.slice(0,start);
    code.append(make('mark',text.slice(start)));
  }
  dd.append(code);
  box.append(dt,dd);
  if(text){
    const button=make('button',undefined,'plain square');
    button.title='Copy '+label.toLowerCase();
    button.setAttribute('aria-label',button.title);
    button.append(icon('copy'));
    button.onclick=()=>copy(text,button);
    box.append(button);
  }
  return box;
}
function populate(article,row) {
  if(article.childElementCount>1)return;
  const detail=make('div',undefined,'detail');
  const comp=make('dl',undefined,'comparison');
  const style=row.State==='pass'?'good':row.State==='fail'?'bad':'';
  const removedQuery=row.Check==='canonical' && row.Change==='fixed' && row.Before.startsWith(row.Actual+'?');
  const highlight=selfCanonical(row);
  comp.append(valueBox('Production',row.Before,'before','layers',removedQuery || (highlight && row.Before===row.Actual)),
    valueBox('Candidate',row.Actual,'candidate '+style,style==='bad'?'stop':style==='good'?'circle':'question',highlight),
    valueBox('Expected',row.Expected,'target','flag'));
  detail.append(comp);
  if(row.State!=='pass' && row.Decision!=='skip'){
    const note=make('div',undefined,'note');
    const hint=row.Decision==='deferred' ? 'Staging is closed on purpose, so this check waits for the live site.' : selfCanonical(row) ? 'Set the canonical URL to the parent product without the SKU query parameter.' :
      row.Change==='no baseline' ? 'Check production access and collect the missing baseline evidence.' : hints[row.Check];
    note.append(icon('bulb'),make('span',hint || 'Review the policy and compare both responses.'));
    detail.append(note);
  }
  const extra=make('div',undefined,'evidence');
  extra.append(make('span',row.Mode+' · '+row.Severity,'policy'));
  if(row.Evidence) extra.append(make('code',row.Evidence));
  detail.append(extra);
  article.append(detail);
}
function entry(row,expanded) {
  const article=make('details'),summary=make('summary',undefined,'row');
  const [label,glyph]=decisions[row.Decision]||['Other','info'];
  const badge=make('span',undefined,'badge '+row.Decision);
  badge.append(icon(glyph),label);
  const path=make('div',undefined,'path');
  path.append(make('code',row.URL),make('small',row.Case+' · '+row.Role));
  const rule=make('div',names[row.Check]||row.Check,'rule');
  rule.append(make('small',row.Rule));
  const change=make('span',undefined,'delta '+row.Change);
  change.append(icon(({fixed:'double',regression:'bolt',existing:'clock',stable:'minus',allowed:'check'})[row.Change]||'info'),capitalize(row.Change));
  const caret=icon('down');
  caret.classList.add('caret');
  summary.append(badge,path,rule,change,caret);
  article.append(summary);
  article.ontoggle=()=>{if(article.open)populate(article,row)};
  if(expanded){populate(article,row);article.open=true}
  return article;
}

const fields={decision:'Decision',rules:'Rule',roles:'Role',changes:'Change'};
const tabs=document.querySelectorAll('[data-tab]');
const size=50;
let offset=0,filtered=data;
const numbers=n=>n.toLocaleString('en-US');
const resetFields=()=>{for(const key of Object.keys(fields))byId(key).value=''};
function reset(){
  resetFields();
  byId('q').value='';
  closeMenus();
  update();
}
function refreshControls() {
  const active=byId('active');
  active.replaceChildren();
  const selection=Object.keys(fields).filter(key=>byId(key).value);
  const isQuick=selection.length===1 && (selection[0]==='decision' && ['block','unknown'].includes(byId('decision').value) ||
    selection[0]==='changes' && byId('changes').value==='fixed');
  const chosen=isQuick?byId('decision').value||byId('changes').value:selection.length?'':'all';
  for(const tab of tabs) tab.setAttribute('aria-pressed',String(tab.dataset.tab===chosen));
  byId('filterCount').hidden=!selection.length||isQuick;
  byId('filterCount').textContent=selection.length;
  active.hidden=!selection.length||isQuick;
  if(!active.hidden){
    for(const key of selection){
      const select=byId(key);
      const chip=make('button',select.options[select.selectedIndex].text);
      chip.title='Clear '+key;
      chip.append(icon('x'));
      chip.onclick=()=>{select.value='';update()};
      active.append(chip);
    }
  }
}
function render(expand) {
  const list=byId('results');
  const slice=filtered.slice(offset,offset+size);
  list.replaceChildren(...slice.map((row,i)=>entry(row,expand&&i===0)));
  byId('empty').hidden=!!filtered.length;
  document.querySelector('.labels').hidden=!filtered.length;
  document.querySelector('nav').hidden=!filtered.length;
  byId('count').textContent=filtered.length===1?'1 check':numbers(offset+1)+'–'+numbers(offset+slice.length)+' of '+numbers(filtered.length)+' checks';
  document.querySelector('.pages').hidden=filtered.length<=size;
  byId('page').textContent=(1+Math.floor(offset/size))+' / '+Math.ceil(filtered.length/size);
  byId('prev').disabled=offset===0;
  byId('next').disabled=offset+size>=filtered.length;
  byId('csv').disabled=!filtered.length;
}
function update(){
  offset=0;
  const term=byId('q').value.trim().toLowerCase();
  const filters=Object.entries(fields).map(([key,value])=>[value,byId(key).value]).filter(pair=>pair[1]);
  filtered=!term&&!filters.length?data:data.filter(row=>filters.every(([key,v])=>row[key]===v) &&
    (!term||Object.values(row).some(s=>s.toLowerCase().includes(term))||names[row.Check]?.toLowerCase().includes(term)));
  refreshControls();
  render(filtered.length===1);
}
for(const [id,key] of Object.entries(fields)){
  const select=byId(id);
  const values=new Set(data.map(row=>row[key]));
  for(const value of Array.from(values).sort()) {
    const label=key==='Decision'?decisions[value][0]:key==='Rule'?value:capitalize(value);
    select.add(new Option(label,value));
  }
  select.onchange=update;
}
for(const tab of tabs){
  const key=tab.dataset.tab;
  const select=byId(key==='fixed'?'changes':'decision');
  if(key!=='all' && !Array.from(select.options).some(option=>option.value===key)) tab.disabled=true;
  tab.onclick=()=>{resetFields();if(key!=='all')select.value=key;update()};
}
byId('q').oninput=update;
byId('apply').onclick=()=>{closeMenus();byId('filter').focus()};
byId('reset').onclick=byId('clear').onclick=reset;
function turn(delta){
  offset+=delta*size;
  render(false);
  document.querySelector('.panel').scrollIntoView({block:'start'});
}
byId('prev').onclick=()=>turn(-1);
byId('next').onclick=()=>turn(1);
if(!data.length){
  document.querySelector('.tools').hidden=true;
  byId('empty').querySelector('strong').textContent='No checks were recorded';
  byId('empty').querySelector('span').textContent=capitalize(report.reason)+'.';
  byId('clear').hidden=true;
}
render(topRow && (topRow.Decision!=='pass'||topRow.Change==='fixed'));

byId('print').onclick=()=>{closeMenus();window.print()};
byId('share').onclick=()=>{
  closeMenus();
  copy(['SEO Release Guard · '+report.verdict+' · '+report.profile,
    report.baseline+' → '+report.build, byId('reason').textContent,
    report.blockers+' blockers · '+report.fixed+' fixed · '+report.unknown+' unverified · '+report.warnings+' warnings'+(report.deferred?' · '+report.deferred+' after release':''),
    byId('proof').textContent.trim()].join('\n'));
};
// Quote every cell and neutralize spreadsheet formulas in website-derived values.
function csvCell(value){
  let str=String(value??'');
  if(/^\s*[=+@-]/.test(str)||/^[\t\r\n]/.test(str)) str="'"+str;
  return '"'+str.replaceAll('"','""')+'"';
}
byId('csv').onclick=()=>{
  closeMenus();
  const columns=['Decision','URL','Case','Role','Rule','Check','Change','State','Expected','Before','Actual','Mode','Severity','Evidence'];
  const parts=['\uFEFF'+columns.join(',')+'\r\n'];
  for(let i=0;i<filtered.length;i+=1000){
    parts.push(filtered.slice(i,i+1000).map(row=>columns.map(key=>csvCell(row[key])).join(',')+'\r\n').join(''));
  }
  const href=URL.createObjectURL(new Blob(parts,{type:'text/csv;charset=utf-8'}));
  const link=make('a');
  link.href=href;
  link.download='seo-guard-'+report.profile+'-'+report.verdict.toLowerCase()+'.csv';
  link.click();
  setTimeout(()=>URL.revokeObjectURL(href),30000);
};
