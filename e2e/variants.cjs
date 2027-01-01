// Browser evidence adapter. The Go process supplies the immutable test inventory.
'use strict';
const { chromium } = require('playwright');
const fs = require('node:fs');
const {createHash} = require('node:crypto');
const input = JSON.parse(fs.readFileSync(0, 'utf8'));

async function observe(page, test) {
  // Listen until the DOM is read. A script can replace the document after
  // goto resolves, then restore the original address with replaceState.
  const documents = [];
  const track = response => {
    if (response.request().isNavigationRequest() && response.frame() === page.mainFrame()) {
      documents.push(response);
    }
  };
  page.on('response',track);
  const url = new URL(input.Origin + test.Path).href;
  let observed;
  try {
    const response = await page.goto(url,{timeout:10000,waitUntil:'domcontentloaded'});
    if (response?.status() === 200) {
      const selection = page.locator('[data-selected-sku][data-price][data-currency]');
      await selection.waitFor({state:'visible',timeout:4000});
      observed = await selection.evaluate(el =>
        [location.href,el.dataset.selectedSku,el.dataset.price,el.dataset.currency]);
    }
  } catch { /* Check any build evidence even when selection failed. */ }
  finally { page.off('response',track); }

  if (input.Header) {
    for (const doc of documents) {
      if (await doc.headerValue(input.Header) !== input.Build) return 'wrong build';
    }
  }
  if (!observed || documents.at(-1)?.status() !== 200) return;
  const [current,sku,price,currency] = observed;
  const reason = current !== url ? 'wrong URL'
    : sku !== test.SKU ? 'wrong SKU'
    : price !== test.Price ? 'wrong price'
    : currency !== test.Currency ? 'wrong currency' : '';
  if (!reason) return 'selected';

  // Compare the same path across builds without exporting raw values.
  const locationKey = new URL(current).origin === input.Origin
    ? current.slice(input.Origin.length) : current;
  const evidence = createHash('sha256')
    .update(JSON.stringify([locationKey,sku,price,currency])).digest('hex').slice(0,24);
  return reason+' [evidence '+evidence+']';
}

(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.GUARD_CHROME || undefined
  });
  const result = Object.create(null);
  try {
    for (const test of input.Cases) {
      const context = await browser.newContext({serviceWorkers: 'block', acceptDownloads: false});
      try {
        const page = await context.newPage();
        await context.route('**/*', route => {
          const req = route.request();
          return new URL(req.url()).origin === input.Origin && req.method() === 'GET'
            ? route.continue() : route.abort();
        });
        result[test.ID] = await observe(page,test);
        if (result[test.ID] === 'wrong build') break;
      } catch { /* the runner marks missing evidence as unknown */ }
      finally { await context.close(); }
    }
  } finally { await browser.close(); }
  process.stdout.write(JSON.stringify(result));
})().catch(() => { process.exitCode=1; });
