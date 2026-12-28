// Browser evidence adapter. The Go process supplies the immutable test inventory.
'use strict';
const { chromium } = require('playwright');
const fs = require('node:fs');
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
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
        if (!response || response.status() !== 200) continue;
        if (input.Header && await response.headerValue(input.Header) !== input.Build) {
          result[test.ID] = 'wrong build';
          break;
        }
        const selection = page.locator('[data-selected-sku][data-price][data-currency]');
        await selection.waitFor({state:'visible',timeout:4000});
        const values = await selection.evaluate(el => ({...el.dataset}));
        result[test.ID] = page.url() !== url ? 'wrong URL'
          : values.selectedSku !== test.SKU ? 'wrong SKU'
          : values.price !== test.Price ? 'wrong price'
          : values.currency !== test.Currency ? 'wrong currency' : 'selected';
      } catch { /* the runner marks missing evidence as unknown */ }
      finally { await context.close(); }
    }
  } finally { await browser.close(); }
  process.stdout.write(JSON.stringify(result));
})().catch(() => { process.exitCode=1; });
