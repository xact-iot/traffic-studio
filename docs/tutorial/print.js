// Prints the tutorial HTML to an A4 PDF with Chromium.
//   node print.js <tutorial.html> <out.pdf>
'use strict';
const path = require('path');
const { chromium } = require(process.env.TS_VIDEO_PLAYWRIGHT || path.join(process.env.HOME, '.local/share/ts-video/node/node_modules/playwright'));

(async () => {
  const [src, out] = process.argv.slice(2);
  const browser = await chromium.launch({ executablePath: process.env.TS_VIDEO_CHROME || undefined });
  const page = await browser.newPage();
  await page.goto('file://' + path.resolve(src), { waitUntil: 'load' });
  const small = 'font: 8pt "Noto Sans", sans-serif; color: #64748b; width: 100%; padding: 0 18mm;';
  await page.pdf({
    path: out, format: 'A4', printBackground: true, displayHeaderFooter: true,
    margin: { top: '20mm', bottom: '18mm', left: '0', right: '0' },
    headerTemplate: `<div style='${small} text-align: right'>Traffic Studio tutorial</div>`,
    footerTemplate: `<div style='${small} text-align: center'><span class="pageNumber"></span></div>`,
    outline: true, tagged: true,
  });
  await browser.close();
})().catch(e => { console.error(e); process.exit(1); });
