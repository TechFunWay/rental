import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { readFile } from 'node:fs/promises'
import { BASE, startBrowser, stopBrowser, getLedgerId } from './e2e-helpers.mjs'
const token=(await readFile('/tmp/tk.txt','utf8')).trim(); const ledgerId=await getLedgerId(token)
let safe,pw,page
try { safe=(await startBrowser(20051)).browser; pw=await chromium.connectOverCDP('http://127.0.0.1:'+safe.port); const ctx=await pw.newContext({viewport:{width:1440,height:900}});
 await ctx.addInitScript(d=>{localStorage.setItem('rental.token',d.token);localStorage.setItem('rental.current_ledger',String(d.ledgerId));localStorage.setItem('rental.security_prompt_dismissed_at',String(Date.now()));localStorage.setItem('rental.donate_permanent_suppressed','1')},{token,ledgerId});
 page=await ctx.newPage(); const errs=[]; page.on('pageerror',e=>errs.push(String(e)));
 await page.goto(BASE+'/admin/tenants',{waitUntil:'domcontentloaded'}); await page.waitForFunction(()=>document.body.innerText.includes('租户管理')); await page.waitForTimeout(700);
 await page.getByRole('button',{name:'合并欠账',exact:true}).click(); await page.waitForFunction(()=>document.body.innerText.includes('自定义订单 / 合并欠账')); await page.waitForTimeout(800);
 await page.setViewportSize({width:375,height:667}); await page.waitForTimeout(400);
 const m=await page.evaluate(()=>({doc:document.documentElement.scrollWidth-window.innerWidth, dialog:(()=>{const ds=[...document.querySelectorAll('.dialog-panel')].filter(d=>d.offsetParent!==null); return ds.length?Math.max(...ds.map(d=>d.scrollWidth-d.clientWidth)):null})()}));
 console.log('CUSTOM_ORDER_MOBILE_OVERFLOW',JSON.stringify(m),'PAGE_ERRORS',errs.length,errs.slice(0,3).join(' | '));
 await page.screenshot({path:'/Users/yiwei/develop/gitea/techfunway-agent/rental/tmp/e2e-custom-order-include/fan-custom-order-include-mobile.png'}); console.log('CUSTOM_ORDER_MOBILE_DONE');
} catch(e){console.error('FAIL',e.stack||e.message);process.exitCode=1} finally {try{await page?.context().close()}catch{};try{await pw?.close()}catch{};await stopBrowser(safe,null);process.exit(process.exitCode||0)}