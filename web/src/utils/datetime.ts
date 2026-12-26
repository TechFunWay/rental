// datetime.ts — 全应用统一的日期时间格式化口径（2026-12-26 用户明确）。
//
// 约定：
//   年月            2026-12
//   年月日          2026-12-26
//   年月日时分秒    2026-12-26 15:43:12
//   时分秒          15:43:12
// 不使用 2026/12/26、2026年12月26日、Dec-26、ISO 的 T 分隔等其它写法。
// 文件名不能包含冒号（Windows 不允许），时间部分改用连字符：
// 2026-12-26_15-43-12。

const pad = (n: number) => String(n).padStart(2, '0')

interface DateParts {
  y: number
  mo: number
  d: number
  hh: number
  mi: number
  ss: number
}

/**
 * 解析常见的无时区日期文本（YYYY-MM-DD、YYYY/M/D、YYYY-MM-DD HH:mm:ss 等）。
 * 手动拆字段而不是 new Date(raw)：Safari 不保证识别空格分隔的日期时间，
 * 且 new Date('2026-12-26') 会按 UTC 解析、在西半球退一天。
 */
function parseLocalParts(raw: string, allowMissingDay = false): DateParts | null {
  const m = /^(\d{4})[-/.](\d{1,2})(?:[-/.](\d{1,2})(?:[ T](\d{1,2}):(\d{1,2})(?::(\d{1,2})(?:\.\d+)?)?)?)?$/.exec(raw)
  if (!m) return null
  if (m[3] == null && !allowMissingDay) return null
  const p: DateParts = {
    y: Number(m[1]),
    mo: Number(m[2]),
    d: m[3] == null ? 1 : Number(m[3]),
    hh: m[4] == null ? 0 : Number(m[4]),
    mi: m[5] == null ? 0 : Number(m[5]),
    ss: m[6] == null ? 0 : Number(m[6]),
  }
  if (p.y < 1900 || p.mo < 1 || p.mo > 12 || p.d < 1 || p.d > 31) return null
  if (p.hh > 23 || p.mi > 59 || p.ss > 59) return null
  return p
}

/** 按本地时区构造并校验日期（拒绝 2026-02-31 这类会被 JS 自动进位的非法日期）。 */
function toLocalDate(p: DateParts): Date | null {
  const dt = new Date(p.y, p.mo - 1, p.d, p.hh, p.mi, p.ss)
  if (
    dt.getFullYear() !== p.y ||
    dt.getMonth() !== p.mo - 1 ||
    dt.getDate() !== p.d ||
    dt.getHours() !== p.hh ||
    dt.getMinutes() !== p.mi ||
    dt.getSeconds() !== p.ss
  ) {
    return null
  }
  return dt
}

function parseDate(value: string | Date | null | undefined): Date | null {
  if (value == null || value === '') return null
  if (value instanceof Date) {
    if (Number.isNaN(value.getTime()) || value.getFullYear() < 1900) return null
    return value
  }
  const raw = String(value).trim()
  if (!raw) return null
  const parts = parseLocalParts(raw)
  if (parts) return toLocalDate(parts)
  // 带时区的 ISO 时间（接口返回的 RFC3339）交给 Date 转成浏览器本地时间。
  const d = new Date(raw)
  // 后端零值时间（0001-01-01）视为空，避免界面出现「0001-01-01 08:05:43」。
  return Number.isNaN(d.getTime()) || d.getFullYear() < 1900 ? null : d
}

function rawText(value: string | Date | null | undefined): string {
  if (value == null) return ''
  return value instanceof Date ? '' : String(value).trim()
}

/** 年月：2026-12。无法解析时返回 fallback（默认「—」）。 */
export function formatMonth(value: string | Date | null | undefined, fallback = '—'): string {
  const raw = rawText(value)
  if (raw) {
    const parts = parseLocalParts(raw, true)
    if (parts) return `${parts.y}-${pad(parts.mo)}`
  }
  const d = parseDate(value)
  if (!d) return fallback
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}`
}

/** 年月日：2026-12-26。 */
export function formatDate(value: string | Date | null | undefined, fallback = '—'): string {
  const raw = rawText(value)
  if (raw) {
    const parts = parseLocalParts(raw)
    const dt = parts ? toLocalDate(parts) : null
    if (dt) return `${dt.getFullYear()}-${pad(dt.getMonth() + 1)}-${pad(dt.getDate())}`
  }
  const d = parseDate(value)
  if (!d) return fallback
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** 年月日时分秒：2026-12-26 15:43:12。 */
export function formatDateTime(value: string | Date | null | undefined, fallback = '—'): string {
  const d = parseDate(value)
  if (!d) return fallback
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** 时分秒：15:43:12。 */
export function formatTime(value: string | Date | null | undefined, fallback = '—'): string {
  const d = parseDate(value)
  if (!d) return fallback
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** 本地今天：YYYY-MM-DD（不要用 toISOString()，那是 UTC 日期，早上 8 点前会退一天）。 */
export function todayDate(now = new Date()): string {
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
}

/** 文件名安全时间戳：2026-12-26_15-43-12（冒号在 Windows 文件名中非法）。 */
export function fileStamp(now = new Date()): string {
  return `${todayDate(now)}_${pad(now.getHours())}-${pad(now.getMinutes())}-${pad(now.getSeconds())}`
}