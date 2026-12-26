import { launchSafeBrowser, CDP } from './cdp-safe.mjs'
const BASE=process.env.RENTAL_BASE_URL||'http://127.0.0.1:18910'
const sleep=ms=>new Promise(r=>setTimeout(r,ms))
const out=[]
function check(name,ok,detail=''){out.push({name,ok:!!ok,detail});process.stdout.write(`${ok?'PASS':'FAIL'} ${name}${detail?' :: '+detail:''}\n`);if(!ok)throw new Error(name+(detail?' :: '+detail:''))}
const browser=await launchSafeBrowser(Number(process.env.RENTAL_E2E_CDP_PORT||20024))
const cdp=await CDP.connect(browser.version)
let session,token='',ledgerId=0
const run=Date.now().toString().slice(-6)
const errors=[]
async function ev(e){return cdp.evaluate(session,e)}
async function waitFor(e,label,timeout=20000){const end=Date.now()+timeout;while(Date.now()<end){try{if(await ev(e))return}catch{}await sleep(150)}throw new Error('等待超时:'+label)}
async function nav(p){await cdp.send('Page.navigate',{url:BASE+p},session);await cdp.waitReady(session);await sleep(700)}
async function api(method,url,body){return ev(`(async()=>{const r=await fetch(${JSON.stringify(url)},{method:${JSON.stringify(method)},headers:{'Content-Type':'application/json','Authorization':'Bearer '+localStorage.getItem('rental.token')},body:${JSON.stringify(body===undefined?null:JSON.stringify(body))}});return{status:r.status,json:await r.json()}})()`)}
async function clickExpr(e,label){const p=await ev(`(()=>{const el=(${e});if(!el)return null;el.scrollIntoView({behavior:'instant',block:'center'});const r=el.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`);if(!p||p.w<=0||p.h<=0)throw new Error('找不到元素:'+label);const hit=await ev(`(()=>{const el=(${e});const h=document.elementFromPoint(${p.x},${p.y});return!!(h&&el&&(h===el||el.contains(h)||h.contains(el)))})()`);if(hit)await cdp.click(session,p.x,p.y);else await ev(`(${e}).click()`);await sleep(350)}
async function clickText(t){await clickExpr(`[...document.querySelectorAll('button')].find(x=>(x.innerText||'').trim()===${JSON.stringify(t)}&&x.offsetParent!==null)`,t)}
async function typeSelector(sel,text){await cdp.typeSelector(session,sel,text);await sleep(150)}
async function dismissOverlays(){for(let i=0;i<4;i++){const label=await ev(`[...document.querySelectorAll('button')].map(b=>(b.innerText||'').trim()).find(t=>['稍后再说','暂不支持','以后再说'].includes(t))`);if(label)await clickText(label);else break}}
async function closeDialog(){await clickExpr(`document.querySelector('.dialog-panel button[aria-label="关闭"]')`,'关闭弹窗');await sleep(300)}
try{
 session=await cdp.open(BASE+'/login',1280,900)
 cdp.on('Runtime.exceptionThrown',session,p=>errors.push(String(p.exceptionDetails?.exception?.description||p.exceptionDetails?.text||'unknown')))
 await waitFor(`document.querySelectorAll('input').length>=2`,'登录表单')
 await typeSelector('input[autocomplete="username"]',process.env.RENTAL_E2E_USER||'weiyi')
 await typeSelector('input[autocomplete="current-password"]',process.env.RENTAL_E2E_PASS||'admin123')
 await cdp.pressKey(session,'Enter')
 await waitFor(`location.pathname.startsWith('/admin')`,'进入后台',20000)
 token=await ev(`localStorage.getItem('rental.token')||''`)
 ledgerId=Number(await ev(`localStorage.getItem('rental.current_ledger')||'0'`))
 if(!ledgerId){const r=await api('GET','/api/rental/ledgers/mine');ledgerId=Number(r.json?.data?.[0]?.id||0)}
 check('验收登录与台账',!!token&&ledgerId>0,`ledger=${ledgerId}`)
 const roomB=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'流程验收',room_no:`FLOW-201-${run}`,default_rent:1000,elec_price:0.8,gas_price:2.5,initial_water:100,initial_elec:200,initial_gas:30})
 const roomBId=Number(roomB.json?.data?.id||0)
 const tenantB=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomBId,name:'退租流程验收',move_in_date:'2026-12-01',deposit:1000,create_first_bill:true})
 const tenantBId=Number(tenantB.json?.data?.id||0)
 check('准备退租验收租户',roomBId>0&&tenantBId>0)
 await nav('/admin/tenants')
 await waitFor(`document.body.innerText.includes('退租流程验收')`,'租户列表')
 // 租户页操作已收进行内「更多」菜单（2026-12-10 起），先展开该租户所在行的更多菜单再点退租。
 await clickExpr(`(()=>{const row=[...document.querySelectorAll('tr')].find(x=>(x.innerText||'').includes('退租流程验收'));return row&&[...row.querySelectorAll('button')].find(b=>(b.innerText||'').trim().startsWith('更多'))})()`,'更多操作菜单')
 await clickText('退租')
 await waitFor(`document.body.innerText.includes('退租结算')&&document.body.innerText.includes('末表读数')&&document.body.innerText.includes('确认并办理退租')`,'退租结算弹窗',25000)
 await clickText('确认并办理退租')
 await waitFor(`document.body.innerText.includes('退租结算单')`,'退租后结算单',25000)
 check('退租后自动打开结算预览',true)
 await clickText('完成')
 await sleep(300)
 const tenantAfter=await api('GET',`/api/rental/tenants?pageSize=100&ledger_id=${ledgerId}`)
 check('退租状态已生效',tenantAfter.json?.data?.items?.find(x=>x.id===tenantBId)?.active===false)
 await dismissOverlays();await sleep(200)
 const roomC=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'流程验收',room_no:`FLOW-202-${run}`,default_rent:1000})
 const roomCId=Number(roomC.json?.data?.id||0)
 const tenantC=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomCId,name:'历史防重验收',move_in_date:'2026-11-01',deposit:1000,create_first_bill:true})
 const tenantCId=Number(tenantC.json?.data?.id||0)
 const billsC=await api('GET',`/api/rental/bills?pageSize=100&room_id=${roomCId}&period=2026-11&ledger_id=${ledgerId}`)
 const novBill=(billsC.json?.data?.items||[])[0]
 check('准备十一月账单',roomCId>0&&tenantCId>0&&!!novBill)
 await api('POST',`/api/rental/bills/${novBill.id}/pay?ledger_id=${ledgerId}`,{amount:novBill.payable,note:'十一月已收'})
 const gen=await api('POST',`/api/rental/bills/generate?ledger_id=${ledgerId}`,{period:'2026-11'})
 const billsC2=await api('GET',`/api/rental/bills?pageSize=100&room_id=${roomCId}&period=2026-11&ledger_id=${ledgerId}`)
 check('已收十一月再一键生成不产生新单',billsC2.json?.data?.items?.length===1,JSON.stringify({gen:gen.json,bills:billsC2.json?.data?.items?.map(b=>({id:b.id,status:b.status,paid:b.paid_amount}))}))
 const dup=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomCId,period:'2026-11',rent:1000})
 check('已收十一月手动建单被拒绝',dup.status===400,JSON.stringify(dup.json||{}))
 const roomD=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'流程验收',room_no:`FLOW-203-${run}`,default_rent:1000})
 const roomDId=Number(roomD.json?.data?.id||0)
 const tenantD=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomDId,name:'合并欠账验收',move_in_date:'2026-10-01',deposit:0,create_first_bill:false})
 const tenantDId=Number(tenantD.json?.data?.id||0)
 const oct=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomDId,period:'2026-10',coverage_start:'2026-10-01',coverage_end:'2026-10-31',calculation_mode:'auto',rent:1000,deposit_fee:0})
 const octBill=oct.json?.data
 const nov=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomDId,period:'2026-11',coverage_start:'2026-11-01',coverage_end:'2026-11-30',calculation_mode:'auto',rent:1000,deposit_fee:0})
 const novBill2=nov.json?.data
 check('准备两张历史未结单',roomDId>0&&tenantDId>0&&!!octBill&&!!novBill2)
 await api('POST',`/api/rental/bills/${octBill.id}/pay?ledger_id=${ledgerId}`,{amount:200,note:'十月部分已收'})
 const statsBefore=await api('GET','/api/rental/stats?period=2026-12')
 await nav('/admin/tenants')
 await waitFor(`document.body.innerText.includes('合并欠账')`,'合并欠账入口')
 await clickText('合并欠账')
 await dismissOverlays()
 await waitFor(`document.body.innerText.includes('自定义订单 / 合并欠账')`,'自定义订单弹窗')
 // 房源选择器已统一为可搜索的 RoomSelect（2026-12-17 起），不再使用原生 select。
 await clickExpr(`document.querySelector('.dialog-panel button[role=combobox]')`,'房源下拉')
 await sleep(250)
 await typeSelector(`input[placeholder="搜索房号 / 区域 / 楼栋 / 租户"]`,`FLOW-203-${run}`)
 await clickExpr(`[...document.querySelectorAll('[role=option]')].find(x=>(x.innerText||'').includes(${JSON.stringify(`FLOW-203-${run}`)}))`,'选择验收房源')
 await waitFor(`document.body.innerText.includes('2026-10')&&document.body.innerText.includes('2026-11')`,'历史账单加载')
 // 合并欠账默认会把目标账期正常费用也算进来；本用例只验证历史欠账合并，取消勾选。
 await clickExpr(`[...document.querySelectorAll('.dialog-panel label')].find(x=>(x.innerText||'').includes('计入目标账期的本期正常费用'))?.querySelector('input')`,'取消计入本期正常费用')
 await typeSelector('.dialog-panel input[placeholder="如：2026 年历史欠账合并"]','历史欠账合并验收')
 await clickExpr(`[...document.querySelectorAll('.dialog-panel label')].find(x=>(x.innerText||'').includes('全选'))?.querySelector('input')`,'全选历史账单')
 await ev(`(()=>{const lab=[...document.querySelectorAll('.dialog-panel label')].find(x=>(x.innerText||'').includes('已结算金额'));const el=lab?.querySelector('input');if(el){el.focus();el.value='300';el.dispatchEvent(new Event('input',{bubbles:true}))}return !!el})()`);
 check('自定义订单预览应付正确',await ev(`document.body.innerText.includes('1,500.00')`))
 await clickText('生成合并欠账订单')
 await waitFor(`!document.body.innerText.includes('自定义订单 / 合并欠账')`,'自定义订单生成完成')
 const orders=await api('GET',`/api/rental/bills?pageSize=100&room_id=${roomDId}&period=2026-12&ledger_id=${ledgerId}`)
 const order=(orders.json?.data?.items||[]).find(b=>(b.remark||'').startsWith('【自定义订单】'))
 check('合并欠账订单落库',order?.payable===1800&&order?.paid_amount===300&&order?.extra_amount===1800,JSON.stringify(order||{}))
 const sources=await api('GET',`/api/rental/bills?pageSize=100&room_id=${roomDId}&ledger_id=${ledgerId}`)
 const octAfter=(sources.json?.data?.items||[]).find(b=>b.id===octBill.id);const novAfter=(sources.json?.data?.items||[]).find(b=>b.id===novBill2.id)
 check('来源账单保持原样',octAfter?.paid_amount===200&&novAfter?.paid_amount===0)
 const statsAfter=await api('GET','/api/rental/stats?period=2026-12')
 const beforeArrears=Number(statsBefore.json?.data?.overall?.outstanding||0)
 const afterArrears=Number(statsAfter.json?.data?.overall?.outstanding||0)
 check('合并欠账后总欠缴只减少已结算金额，不双计',Math.abs((afterArrears-beforeArrears)+300)<0.01,JSON.stringify({beforeArrears,afterArrears,delta:afterArrears-beforeArrears}))
 const dupOrder=await api('POST',`/api/rental/custom-orders?ledger_id=${ledgerId}`,{room_id:roomDId,period:'2026-12',coverage_start:'2026-12-01',coverage_end:'2026-12-31',title:'重复复制',source_bill_ids:[octBill.id,novBill2.id],settled_amount:0,note:''})
 check('同一批来源不能重复复制',dupOrder.status===400,JSON.stringify(dupOrder.json||{}))
 const roomE=await api('POST',`/api/rental/rooms?ledger_id=${ledgerId}`,{community:'流程验收',room_no:`FLOW-204-${run}`,default_rent:1000})
 const roomEId=Number(roomE.json?.data?.id||0)
 const tenantE=await api('POST',`/api/rental/tenants?ledger_id=${ledgerId}`,{room_id:roomEId,name:'默认区间防重验收',move_in_date:'2026-10-01',deposit:0,create_first_bill:false})
 const longBill=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomEId,period:'2026-10',coverage_start:'2026-10-01',coverage_end:'2026-12-31',calculation_mode:'auto',rent:3000,deposit_fee:0})
 const longBillId=Number(longBill.json?.data?.id||0)
 await api('POST',`/api/rental/bills/${longBillId}/pay?ledger_id=${ledgerId}`,{amount:3000,note:'长周期已收'})
 const defaultDup=await api('POST',`/api/rental/bills?ledger_id=${ledgerId}`,{room_id:roomEId,period:'2026-11',rent:1000})
 check('手动默认区间不能绕过已收长周期防重',defaultDup.status===400,JSON.stringify(defaultDup.json||{}))
 const negativeMeter=await api('POST',`/api/rental/meter-records?ledger_id=${ledgerId}`,{room_id:roomEId,period:'2026-11',water:-1,elec:0,gas:0})
 check('集中/单房抄表服务端拒绝负数读数',negativeMeter.status===400,JSON.stringify(negativeMeter.json||{}))
 await cdp.send('Emulation.setDeviceMetricsOverride',{width:375,height:667,deviceScaleFactor:1,mobile:true},session)
 await nav('/admin/tenants')
 await waitFor(`document.body.innerText.includes('合并欠账')`,'手机合并欠账入口')
 await clickText('合并欠账')
 await dismissOverlays()
 await waitFor(`document.body.innerText.includes('自定义订单 / 合并欠账')`,'手机自定义订单弹窗')
 check('手机自定义订单弹窗无横向溢出',await ev(`document.documentElement.scrollWidth<=document.documentElement.clientWidth+1`),await ev(`String(document.documentElement.scrollWidth-document.documentElement.clientWidth)`))
 check('页面无 JS 异常',errors.length===0,errors.join(' | '))
 process.stdout.write(`V098_FLOW_E2E_PASS count=${out.length}\n`)
}catch(e){try{if(session)await cdp.screenshot(session,'rental-v098-flow-failure.png')}catch{}process.stdout.write(`V098_FLOW_E2E_FAIL ${e.stack||e}\n`);process.exitCode=1}finally{cdp.close();browser.child.kill('SIGTERM')}
