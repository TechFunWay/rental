import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, startBrowser, stopBrowser } from './e2e-helpers.mjs'
const OUT=path.resolve(import.meta.dirname,'../../tmp/e2e-fan-fixes'); await mkdir(OUT,{recursive:true})
const token=(await readFile('/tmp/tk.txt','utf8')).trim()
let safe,pw,page
try {
 safe=(await startBrowser(20049)).browser; pw=await chromium.connectOverCDP('http://127.0.0.1:'+safe.port); const ctx=await pw.newContext({viewport:{width:1440,height:900}});
 await ctx.addInitScript((d)=>{localStorage.setItem('rental.token',d.token);localStorage.setItem('rental.current_ledger','1');localStorage.setItem('rental.security_prompt_dismissed_at',String(Date.now()));localStorage.setItem('rental.donate_permanent_suppressed','1')},{token});
 page=await ctx.newPage(); const errs=[]; page.on('pageerror',e=>errs.push(String(e)))
 await page.goto(BASE+'/admin/tenants',{waitUntil:'domcontentloaded'}); await page.waitForFunction(()=>document.body.innerText.includes('租户管理')); await page.waitForTimeout(600);
 const row=page.locator('tbody tr').filter({hasText:'李雷'}).first(); await row.getByRole('button',{name:'编辑',exact:true}).click(); await page.waitForFunction(()=>document.body.innerText.includes('租金与单价覆盖（按租户）'));
 const td=page.locator('.dialog-panel:visible').filter({hasText:'编辑租户'}).last(); const label=td.locator('label').filter({hasText:'自定义水费'}).first(); await label.scrollIntoViewIfNeeded(); await page.waitForTimeout(200); await label.locator('input[type=checkbox]').check(); await page.waitForTimeout(200);
 await page.setViewportSize({width:375,height:667}); await page.waitForTimeout(400); await label.scrollIntoViewIfNeeded(); await page.waitForTimeout(200);
 const waterOverflow=await page.evaluate(()=>({doc:document.documentElement.scrollWidth-window.innerWidth,dialog:(()=>{const d=document.querySelector('.dialog-panel:not([style*="display: none"])')||document.querySelector('.dialog-panel'); return d?d.scrollWidth-d.clientWidth:null})()}));
 console.log('WATER_MOBILE_OVERFLOW', JSON.stringify(waterOverflow)); await page.screenshot({path:path.join(OUT,'fan-tenant-water-mobile.png')});
 await page.goto(BASE+'/admin/meters',{waitUntil:'domcontentloaded'}); await page.waitForFunction(()=>document.body.innerText.includes('抄表记录')); await page.waitForTimeout(500);
 await page.getByRole('button',{name:'录入读数',exact:true}).click(); await page.waitForFunction(()=>document.body.innerText.includes('只看租出房间')); await page.setViewportSize({width:375,height:667}); await page.waitForTimeout(400);
 const meterOverflow=await page.evaluate(()=>({doc:document.documentElement.scrollWidth-window.innerWidth})); console.log('METER_MOBILE_OVERFLOW', JSON.stringify(meterOverflow)); await page.screenshot({path:path.join(OUT,'fan-meter-rented-only-mobile.png')});
 console.log('MOBILE_PAGE_ERRORS', errs.length, errs.slice(0,3).join(' | ')); console.log('FAN_FIXES_MOBILE_CHECK_DONE')
} catch(e) { console.error('ERR', e.stack||e.message); process.exitCode=1 } finally { try{await page?.context().close()}catch{}; try{await pw?.close()}catch{}; await stopBrowser(safe,null); process.exit(process.exitCode||0) }