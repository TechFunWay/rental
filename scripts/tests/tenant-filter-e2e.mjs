import { launchSafeBrowser, CDP } from './cdp-safe.mjs'
const BASE=process.env.RENTAL_BASE_URL||'http://127.0.0.1:18910'
const sleep=ms=>new Promise(r=>setTimeout(r,ms))
const browser=await launchSafeBrowser(Number(process.env.RENTAL_E2E_CDP_PORT||20027))
const cdp=await CDP.connect(browser.version)
let session,token='',ledgerId=0
const roomIds=[],tenantIds=[]
async function ev(e){return cdp.evaluate(session,e)}
async function waitFor(e,label,timeout=20000){const end=Date.now()+timeout;while(Date.now()<end){try{if(await ev(e))return}catch{}await sleep(150)}throw new Error('timeout '+label)}
async function nav(p){await cdp.send('Page.navigate',{url:BASE+p},session);await cdp.waitReady(session);await sleep(700)}
async function api(method,url,body){return ev(`(async()=>{const r=await fetch(${JSON.stringify(url)},{method:${JSON.stringify(method)},headers:{'Content-Type':'application/json','Authorization':'Bearer '+localStorage.getItem('rental.token')},body:${JSON.stringify(body===undefined?null:JSON.stringify(body))}});return{status:r.status,json:await r.json()}})()`)}
async function clickEl(e,label){const p=await ev(`(()=>{const el=(${e});if(!el)return null;el.scrollIntoView({behavior:'instant',block:'center'});const r=el.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`);if(!p||p.w<=0||p.h<=0)throw new Error('missing '+label);await cdp.click(session,p.x,p.y);await sleep(350)}
async function dismissOverlays(){for(let i=0;i<4;i++){const label=await ev(`[...document.querySelectorAll('button')].map(b=>(b.innerText||'').trim()).find(t=>['稍后再说','暂不支持','以后再说'].includes(t))`);if(!label)break;await clickEl(`[...document.querySelectorAll('button')].find(b=>(b.innerText||'').trim()===${JSON.stringify(label)})`,label)}}
try{
 session=await cdp.open(BASE+'/login',1280,900)
 await waitFor(`document.querySelectorAll('input').length>=2`,'login')
 await cdp.typeSelector(session,'input[autocomplete="username"]',process.env.RENTAL_E2E_USER||'weiyi');await sleep(100)
 await cdp.typeSelector(session,'input[autocomplete="current-password"]',process.env.RENTAL_E2E_PASS||'admin123');await sleep(100)
 await cdp.pressKey(session,'Enter')
 await waitFor(`location.pathname.startsWith('/admin')`,'admin')
 await dismissOverlays()
 token=await ev(`localStorage.getItem('rental.token')||''`)
 ledgerId=Number(await ev(`localStorage.getItem('rental.current_ledger')||'0'`))
 const run=Date.now().toString().slice(-6)
 const occupied='FILTER-A-'+run, vacant='FILTER-B-'+run
 for(const roomNo of [occupied,vacant]){const r=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'过滤验收',room_no:roomNo,default_rent:1000});roomIds.push(Number(r.json?.data?.id||0))}
 const t=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomIds[0],name:'过滤租户-'+run,move_in_date:'2026-12-01',deposit:0,create_first_bill:false})
 tenantIds.push(Number(t.json?.data?.id||0))
 await nav('/admin/tenants');await dismissOverlays()
 await waitFor(`document.body.innerText.includes('登记租户')`,'tenants')
 await clickEl(`[...document.querySelectorAll('button')].find(b=>(b.innerText||'').trim()==='＋ 登记租户')`,'register')
 await waitFor(`document.body.innerText.includes('显示已租房间')`,'form')
 // 房源选择已统一为可搜索的 RoomSelect（2026-12-17 起），选项渲染在 body 的 role=option 中。
 await clickEl(`document.querySelector('.dialog-panel button[role=combobox]')`,'room combo')
 await waitFor(`document.querySelectorAll('[role=option]').length>0`,'room options')
 const hidden=await ev(`![...document.querySelectorAll('[role=option]')].some(o=>(o.innerText||'').includes('${occupied}'))`)
 if(!hidden) throw new Error('occupied room visible by default')
 await clickEl(`[...document.querySelectorAll('.dialog-panel label')].find(x=>(x.innerText||'').includes('显示已租房间'))?.querySelector('input')`,'toggle')
 await waitFor(`!document.querySelector('[role=listbox]')`,'room panel closed')
 await sleep(200)
 await clickEl(`document.querySelector('.dialog-panel button[role=combobox]')`,'room combo again')
 await waitFor(`document.querySelectorAll('[role=option]').length>0`,'room options again')
 const shown=await ev(`[...document.querySelectorAll('[role=option]')].some(o=>(o.innerText||'').includes('${occupied}'))`)
 if(!shown) throw new Error('occupied room missing after toggle')
 await cdp.send('Emulation.setDeviceMetricsOverride',{width:375,height:667,deviceScaleFactor:1,mobile:true},session)
 await nav('/admin/tenants');await dismissOverlays()
 await waitFor(`document.body.innerText.includes('登记租户')`,'mobile tenants')
 const noOverflow=await ev(`document.documentElement.scrollWidth<=document.documentElement.clientWidth+1`)
 if(!noOverflow) throw new Error('mobile tenants overflow')
 process.stdout.write('TENANT_FILTER_E2E_PASS default_hidden=true toggle_shown=true mobile_no_overflow=true\n')
}catch(e){try{if(session)await cdp.screenshot(session,'tenant-filter-e2e-failure.png')}catch{}process.stdout.write('TENANT_FILTER_E2E_FAIL '+e.stack+'\n');process.exitCode=1}finally{
 if(token)for(const id of tenantIds)try{await api('DELETE',`/api/rental/tenants/${id}?ledger_id=${ledgerId}`)}catch{}
 if(token)for(const id of roomIds)try{await api('DELETE',`/api/rental/rooms/${id}?ledger_id=${ledgerId}`)}catch{}
 cdp.close();browser.child.kill('SIGTERM')
}
