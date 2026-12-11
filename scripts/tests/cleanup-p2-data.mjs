const base=process.env.RENTAL_BASE_URL||'http://127.0.0.1:18910'
const login=await fetch(base+'/api/auth/login',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({username:process.env.RENTAL_E2E_USER||'e2e',password:process.env.RENTAL_E2E_PASS||'E2E12345'})})
const auth=await login.json()
const token=auth.data.token
const headers={Authorization:'Bearer '+token,'Content-Type':'application/json'}
async function api(method,url,body){const r=await fetch(base+url,{method,headers,body:body?JSON.stringify(body):undefined});const j=await r.json();if(j.code!==0)throw new Error(method+' '+url+' '+JSON.stringify(j));return j.data}
const ledgers=await api('GET','/api/rental/ledgers/mine')
const ledgerId=ledgers[0]?.id
if(!ledgerId)throw new Error('No ledger found for cleanup')
const rooms=await api('GET','/api/rental/rooms?keyword=P2-&pageSize=100&ledger_id='+ledgerId)
let bills=0,tenants=0,fees=0
for(const r of rooms.items){
  const bs=await api('GET',`/api/rental/bills?room_id=${r.id}&pageSize=100&ledger_id=${ledgerId}`)
  for(const b of bs.items){await api('DELETE',`/api/rental/bills/${b.id}?ledger_id=${ledgerId}`);bills++}
  const ts=await api('GET',`/api/rental/tenants?room_id=${r.id}&pageSize=100&ledger_id=${ledgerId}`)
  for(const t of ts.items){
    const fs=await api('GET',`/api/rental/tenants/${t.id}/fee-items`)
    for(const f of fs.items||[]){await api('DELETE',`/api/rental/tenants/${t.id}/fee-items/${f.id}`);fees++}
    await api('DELETE',`/api/rental/tenants/${t.id}?ledger_id=${ledgerId}`);tenants++
  }
  await api('DELETE',`/api/rental/rooms/${r.id}?ledger_id=${ledgerId}`)
}
const feeItems=await api('GET','/api/rental/fee-items')
for(const f of feeItems.filter(x=>String(x.name||'').startsWith('默认停车费-'))){await api('DELETE','/api/rental/fee-items/'+f.id);fees++}
console.log(JSON.stringify({rooms:rooms.items.length,bills,tenants,fees}))
