import { launchSafeBrowser, CDP } from './cdp-safe.mjs'
const BASE=process.env.RENTAL_BASE_URL||'http://127.0.0.1:18910'
const sleep=ms=>new Promise(r=>setTimeout(r,ms))
const browser=await launchSafeBrowser(Number(process.env.RENTAL_E2E_CDP_PORT||20026))
const cdp=await CDP.connect(browser.version)
let session,token='',ledgerId=0,roomId=0,tenantId=0,billId=0,meterId=0
const errors=[]
async function ev(e){return cdp.evaluate(session,e)}
async function waitFor(e,label,timeout=20000){const end=Date.now()+timeout;while(Date.now()<end){try{if(await ev(e))return}catch{}await sleep(150)}throw new Error('timeout '+label)}
async function nav(p){await cdp.send('Page.navigate',{url:BASE+p},session);await cdp.waitReady(session);await sleep(700)}
async function api(method,url,body){return ev(`(async()=>{const r=await fetch(${JSON.stringify(url)},{method:${JSON.stringify(method)},headers:{'Content-Type':'application/json','Authorization':'Bearer '+localStorage.getItem('rental.token')},body:${JSON.stringify(body===undefined?null:JSON.stringify(body))}});return{status:r.status,json:await r.json()}})()`)}
async function clickEl(e,label){const p=await ev(`(()=>{const el=(${e});if(!el)return null;el.scrollIntoView({behavior:'instant',block:'center'});const r=el.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`);if(!p||p.w<=0||p.h<=0)throw new Error('missing '+label);await cdp.click(session,p.x,p.y);await sleep(350)}
async function dismissOverlays(){for(let i=0;i<4;i++){const label=await ev(`[...document.querySelectorAll('button')].map(b=>(b.innerText||'').trim()).find(t=>['稍后再说','暂不支持','以后再说'].includes(t))`);if(!label)break;await clickEl(`[...document.querySelectorAll('button')].find(b=>(b.innerText||'').trim()===${JSON.stringify(label)})`,label)}}
try{
 session=await cdp.open(BASE+'/login',1280,900)
 await cdp.send('Network.enable',{},session)
 cdp.on('Network.requestWillBeSent',session,p=>{if(p.request.method==='PUT'&&p.request.url.includes('/api/rental/bills/'))process.stdout.write('PUT_PAYLOAD '+p.request.postData+'\n')})
 cdp.on('Runtime.exceptionThrown',session,p=>errors.push(String(p.exceptionDetails?.exception?.description||p.exceptionDetails?.text||'unknown')))
 await waitFor(`document.querySelectorAll('input').length>=2`,'login')
 await cdp.typeSelector(session,'input[autocomplete="username"]',process.env.RENTAL_E2E_USER||'weiyi');await sleep(100)
 await cdp.typeSelector(session,'input[autocomplete="current-password"]',process.env.RENTAL_E2E_PASS||'admin123');await sleep(100)
 await cdp.pressKey(session,'Enter')
 await waitFor(`location.pathname.startsWith('/admin')`,'admin')
 await dismissOverlays()
 token=await ev(`localStorage.getItem('rental.token')||''`)
 ledgerId=Number(await ev(`localStorage.getItem('rental.current_ledger')||'0'`))
 const run=Date.now().toString().slice(-6)
 const roomNo='ITEM-'+run
 const tenantName='自定义项验收-'+run
 const room=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'自定义项验收',room_no:roomNo,default_rent:1200,elec_price:0.8,gas_price:2.5,initial_water:100,initial_elec:200,initial_gas:30})
 roomId=Number(room.json?.data?.id||0)
 const tenant=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomId,name:tenantName,move_in_date:'2026-12-01',deposit:1200,create_first_bill:false})
 tenantId=Number(tenant.json?.data?.id||0)
 const bill=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomId,period:'2026-12',coverage_start:'2026-12-01',coverage_end:'2026-12-31',calculation_mode:'auto',rent:1200})
 billId=Number(bill.json?.data?.id||0)
 if(!roomId||!tenantId||!billId) throw new Error('fixture failed '+JSON.stringify({room,tenant,bill}))
 await nav('/admin/bills')
 await dismissOverlays()
 await cdp.typeSelector(session,'input[placeholder="搜索房号或租户…"]',tenantName)
 await cdp.pressKey(session,'Enter')
 await sleep(800)
 await waitFor(`document.body.innerText.includes('${tenantName}')`,'bill list')
 await clickEl(`(()=>{const row=[...document.querySelectorAll('tr')].find(x=>(x.innerText||'').includes('${tenantName}'));return row&&[...row.querySelectorAll('button')].find(b=>(b.innerText||'').trim()==='编辑')})()`,'edit')
 await waitFor(`document.body.innerText.includes('自定义收取项目')`,'edit form')
 await dismissOverlays()
 const dialogReady=await ev(`(()=>{const d=[...document.querySelectorAll('.dialog-panel')].find(x=>x.offsetParent!==null&&(x.innerText||'').includes('编辑账单')&&(x.innerText||'').includes('自定义收取项目'));if(!d)return false;window.__itemDialog=d;return true})()`)
 if(!dialogReady) throw new Error('visible edit dialog not found')
 const before=await ev(`window.__itemDialog.querySelectorAll('input[aria-label="第 1 个项目名称"]').length`)
 if(before===0) await clickEl(`[...window.__itemDialog.querySelectorAll('button')].find(b=>(b.innerText||'').trim()==='+ 添加')`,'add item')
 await ev(`(()=>{const d=window.__itemDialog;const el=d.querySelector('input[aria-label="第 1 个项目名称"]');if(!el)throw new Error('missing name');const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')?.set;if(setter)setter.call(el,'维修费');else el.value='维修费';el.dispatchEvent(new Event('input',{bubbles:true}));return true})()`)
 await sleep(200)
 await ev(`(()=>{const d=window.__itemDialog;const el=d.querySelector('input[aria-label="第 1 个项目金额"]');if(!el)throw new Error('missing amount');const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')?.set;if(setter)setter.call(el,'200');else el.value='200';el.dispatchEvent(new Event('input',{bubbles:true}));return true})()`)
 await sleep(200)
 await dismissOverlays()
 await clickEl(`window.__itemDialog.querySelector('button[type="submit"]')`,'save')
 await waitFor(`!document.body.innerText.includes('自定义收取项目')`,'saved')
 const detail=await api('GET',`/api/rental/bills/${billId}?ledger_id=${ledgerId}`)
 const item=(detail.json?.data?.items||[]).find(x=>x.name==='维修费')
 if(item?.amount!==200||detail.json?.data?.bill?.extra_amount!==200) throw new Error('item not persisted '+JSON.stringify(detail.json))
 if(errors.length) throw new Error('JS errors '+errors.join(' | '))
 process.stdout.write('CUSTOM_ITEM_E2E_PASS bill='+billId+' amount='+item.amount+'\n')
}catch(e){try{if(session)await cdp.screenshot(session,'custom-item-e2e-failure.png')}catch{}process.stdout.write('CUSTOM_ITEM_E2E_FAIL '+e.stack+'\n');process.exitCode=1}finally{
 if(token&&billId)try{await api('DELETE',`/api/rental/bills/${billId}?ledger_id=${ledgerId}`)}catch{}
 if(token&&tenantId)try{await api('DELETE',`/api/rental/tenants/${tenantId}?ledger_id=${ledgerId}`)}catch{}
 if(token&&roomId)try{await api('DELETE',`/api/rental/rooms/${roomId}?ledger_id=${ledgerId}`)}catch{}
 cdp.close();browser.child.kill('SIGTERM')
}
