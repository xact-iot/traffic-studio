// Prints the overview HTML to an A4 PDF with Chromium.
//   node print.js <overview.html> <out.pdf>
'use strict';
const path = require('path');
const { chromium } = require(process.env.TS_VIDEO_PLAYWRIGHT || path.join(process.env.HOME, '.local/share/ts-video/node/node_modules/playwright'));

(async () => {
  const [src, out] = process.argv.slice(2);
  const browser = await chromium.launch({ executablePath: process.env.TS_VIDEO_CHROME || undefined });
  const page = await browser.newPage();
  await page.goto('file://' + path.resolve(src), { waitUntil: 'load' });
  await page.pdf({ path: out, format: 'A4', printBackground: true, preferCSSPageSize: true, outline: true, tagged: true });
  await browser.close();
})().catch(e => { console.error(e); process.exit(1); });
