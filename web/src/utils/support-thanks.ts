// 支持作者点击【已支持】后的统一感谢动画（不依赖 Vue/框架，所有应用同一套文案与动效）。
let styleAdded = false
let current: HTMLDivElement | null = null
let removeTimer: number | null = null

const STYLE_ID = 'support-thanks-style'
const CSS = `
.support-thanks-overlay{position:fixed;inset:0;z-index:4000;display:flex;align-items:center;justify-content:center;pointer-events:none;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}
.support-thanks-wrap{position:relative;animation:support-thanks-pop .58s cubic-bezier(.18,1.35,.32,1) both}
.support-thanks-card{position:relative;min-width:196px;padding:18px 26px 15px;border-radius:24px;background:#fff;border:1px solid rgba(244,63,94,.16);box-shadow:0 18px 44px rgba(225,29,72,.24),0 4px 12px rgba(15,23,42,.1);text-align:center}
.support-thanks-heart{width:46px;height:46px;margin:0 auto 6px;border-radius:16px;display:grid;place-items:center;background:#ffe4e6;font-size:25px;line-height:1;animation:support-thanks-heart 1s ease-in-out infinite}
.support-thanks-title{font-size:18px;font-weight:800;color:#be123c;letter-spacing:.5px;line-height:1.2}
.support-thanks-sub{margin-top:4px;font-size:11px;color:#6b7280;line-height:1.3}
.support-thanks-particle{position:absolute;left:50%;top:50%;font-size:15px;line-height:1;opacity:0;pointer-events:none;animation:support-thanks-fly 1.15s cubic-bezier(.15,.7,.3,1) var(--delay,0s) both}
.support-thanks-overlay.is-leaving{animation:support-thanks-out .26s ease-in both}
@keyframes support-thanks-pop{0%{opacity:0;transform:scale(.45) rotate(-7deg)}55%{opacity:1;transform:scale(1.08) rotate(3deg)}78%{transform:scale(.97) rotate(-1deg)}100%{opacity:1;transform:scale(1) rotate(0)}}
@keyframes support-thanks-heart{0%,100%{transform:scale(1) rotate(-4deg)}35%{transform:scale(1.18) rotate(8deg)}65%{transform:scale(.95) rotate(-6deg)}}
@keyframes support-thanks-fly{0%{opacity:0;transform:translate(-50%,-50%) scale(.3) rotate(0)}18%{opacity:1}100%{opacity:0;transform:translate(calc(-50% + var(--dx,0px)),calc(-50% + var(--dy,0px))) scale(1.15) rotate(var(--rot,0deg))}}
@keyframes support-thanks-out{to{opacity:0;transform:scale(.94)}}
@media (prefers-reduced-motion:reduce){.support-thanks-wrap,.support-thanks-heart,.support-thanks-particle{animation:none}.support-thanks-particle{display:none}.support-thanks-overlay.is-leaving{animation-duration:.01s}}
`

const THANKS_TIERS = [
  { min: 200, face: '😭', sub: '感动到想哭，爱心收到啦～' },
  { min: 50, face: '🥳', sub: '开心到原地蹦起来！' },
  { min: 10, face: '🤩', sub: '眼睛都亮啦，谢谢～' },
  { min: 1, face: '😄', sub: '开心到转圈圈～' },
  { min: 0, face: '🥰', sub: '爱心收到啦，蹦跶一下～' },
]

/** 金额越大，感谢表情越夸张；0 元或未填写按最低档走。 */
export function supportThanksMood(amount: number = 0): { face: string; sub: string } {
  const value = Number.isFinite(Number(amount)) ? Math.max(0, Number(amount)) : 0
  return THANKS_TIERS.find((tier) => value >= tier.min) || THANKS_TIERS[THANKS_TIERS.length - 1]
}

function ensureStyle(): void {
  if (styleAdded || document.getElementById(STYLE_ID)) { styleAdded = true; return }
  const style = document.createElement('style')
  style.id = STYLE_ID
  style.textContent = CSS
  document.head.appendChild(style)
  styleAdded = true
}

/** 弹出一段约 1.7 秒的调皮感谢动画，自动消失且不阻挡页面点击；金额越大表情越夸张。 */
export function showSupportThanks(amount: number = 0): void {
  if (typeof document === 'undefined' || typeof window === 'undefined') return
  ensureStyle()
  if (removeTimer !== null) { window.clearTimeout(removeTimer); removeTimer = null }
  if (current) current.remove()

  const mood = supportThanksMood(amount)
  const overlay = document.createElement('div')
  overlay.className = 'support-thanks-overlay'
  overlay.setAttribute('role', 'status')
  overlay.setAttribute('aria-live', 'polite')
  overlay.innerHTML = `
    <div class="support-thanks-wrap">
      <span class="support-thanks-particle" style="--dx:-84px;--dy:-58px;--rot:-28deg;--delay:.04s;color:#fb7185">❤</span>
      <span class="support-thanks-particle" style="--dx:82px;--dy:-68px;--rot:24deg;--delay:.1s;color:#f59e0b">✦</span>
      <span class="support-thanks-particle" style="--dx:-96px;--dy:-6px;--rot:-12deg;--delay:.16s;color:#f472b6">♥</span>
      <span class="support-thanks-particle" style="--dx:94px;--dy:-14px;--rot:18deg;--delay:.08s;color:#fb7185">❤</span>
      <span class="support-thanks-particle" style="--dx:-68px;--dy:42px;--rot:-20deg;--delay:.2s;color:#fbbf24">✦</span>
      <span class="support-thanks-particle" style="--dx:70px;--dy:46px;--rot:26deg;--delay:.14s;color:#f472b6">♥</span>
      <span class="support-thanks-particle" style="--dx:-34px;--dy:-88px;--rot:-8deg;--delay:.22s;color:#f59e0b">✦</span>
      <span class="support-thanks-particle" style="--dx:38px;--dy:-94px;--rot:10deg;--delay:.18s;color:#fb7185">❤</span>
      <div class="support-thanks-card">
        <div class="support-thanks-heart" aria-hidden="true">${mood.face}</div>
        <div class="support-thanks-title">感谢支持！</div>
        <div class="support-thanks-sub">${mood.sub}</div>
      </div>
    </div>`
  document.body.appendChild(overlay)
  current = overlay
  removeTimer = window.setTimeout(() => {
    overlay.classList.add('is-leaving')
    removeTimer = window.setTimeout(() => {
      overlay.remove()
      if (current === overlay) current = null
      removeTimer = null
    }, 260)
  }, 1700)
}
