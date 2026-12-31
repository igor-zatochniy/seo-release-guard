// Browser evidence adapter. The Go process supplies the immutable test inventory.
'use strict';
const { chromium } = require('playwright');
const fs = require('node:fs');
const {createHash} = require('node:crypto');
const input = JSON.parse(fs.readFileSync(0, 'utf8'));

async function matchesBuild(response) {
  if (!input.Header) return true;
  // goto returns only the final response. Inspect its navigation chain,
  // excluding subresources and iframe requests.
  for (let hop = response; ; ) {
    if (await hop.headerValue(input.Header) !== input.Build) return false;
    const previous = hop.request().redirectedFrom();
    if (!previous) return true;
    hop = await previous.response();
    if (!hop) return false;
  }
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
        const url = input.Origin + test.Path;
        const response = await page.goto(url, {timeout: 10000, waitUntil:'domcontentloaded'});
        if (!response) continue;
        if (!await matchesBuild(response)) {
          result[test.ID] = 'wrong build';
          break;
        }
        if (response.status() !== 200) continue;
        const selection = page.locator('[data-selected-sku][data-price][data-currency]');
        await selection.waitFor({state:'visible',timeout:4000});
        const [current,sku,price,currency] = await selection.evaluate(el =>
          [location.href,el.dataset.selectedSku,el.dataset.price,el.dataset.currency]);
        const reason = current !== url ? 'wrong URL'
          : sku !== test.SKU ? 'wrong SKU'
          : price !== test.Price ? 'wrong price'
          : currency !== test.Currency ? 'wrong currency' : '';
        if (!reason) {
          result[test.ID] = 'selected';
          continue;
        }
        // Compare the same path across builds without exporting raw values.
        const locationKey = new URL(current).origin === input.Origin
          ? current.slice(input.Origin.length) : current;
        const evidence = createHash('sha256')
          .update(JSON.stringify([locationKey,sku,price,currency])).digest('hex').slice(0,24);
        result[test.ID] = reason+' [evidence '+evidence+']';
      } catch { /* the runner marks missing evidence as unknown */ }
      finally { await context.close(); }
    }
  } finally { await browser.close(); }
  process.stdout.write(JSON.stringify(result));
})().catch(() => { process.exitCode=1; });
