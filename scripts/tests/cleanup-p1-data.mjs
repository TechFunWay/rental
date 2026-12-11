const base=process.env.RENTAL_BASE_URL||'http://127.0.0.1:18910'
const login=await fetch(base+'/api/auth/login',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({username:process.env.RENTAL_E2E_USER||'e2e',password:process.env.RENTAL_E2E_PASS||'E2E12345'})})
const auth=await login.json()
const token=auth.data.token
const headers={Authorization:'Bearer '+token,'Content-Type':'application/json'}
async function api(method,url,body){const r=await fetch(base+url,{method,headers,body:body?JSON.stringify(body):undefined});const j=await r.json();if(j.code!==0)throw new Error(method+' '+url+' '+JSON.stringify(j));return j.data}
const ledgers=await api('GET','/api/rental/ledgers/mine')
const ledgerId=ledgers[0]?.id
if(!ledgerId)throw new Error('No ledger found for cleanup')
const ledger='&ledger_id='+ledgerId
const bills=await api('GET','/api/rental/bills?keyword=P1-&pageSize=100'+ledger)
for(const b of bills.items) await api('DELETE',`/api/rental/bills/${b.id}?ledger_id=${ledgerId}`)
const old=await api('GET','/api/rental/bills?period=2031-03&pageSize=100'+ledger)
for(const b of old.items) await api('DELETE',`/api/rental/bills/${b.id}?ledger_id=${ledgerId}`)
const future=await api('GET','/api/rental/bills?period_from=2099-01&period_to=2099-12&pageSize=100'+ledger)
for(const b of future.items) await api('DELETE',`/api/rental/bills/${b.id}?ledger_id=${ledgerId}`)
const rooms=await api('GET','/api/rental/rooms?keyword=P1-&pageSize=100'+ledger)
let tenantCount=0
for(const r of rooms.items){const ts=await api('GET',`/api/rental/tenants?room_id=${r.id}&pageSize=100&ledger_id=${ledgerId}`);for(const t of ts.items){await api('DELETE',`/api/rental/tenants/${t.id}?ledger_id=${ledgerId}`);tenantCount++}}
for(const r of rooms.items) await api('DELETE',`/api/rental/rooms/${r.id}?ledger_id=${ledgerId}`)
const meters=await api('GET','/api/rental/meter-records?pageSize=100'+ledger)
for(const m of meters.items.filter(x=>String(x.note||'').startsWith('P1-E2E-'))) await api('DELETE',`/api/rental/meter-records/${m.id}?ledger_id=${ledgerId}`)
console.log(JSON.stringify({bills:bills.items.length,oldBills:old.items.length,futureBills:future.items.length,rooms:rooms.items.length,meters:meters.items.filter(x=>String(x.note||'').startsWith('P1-E2E-')).length}))
