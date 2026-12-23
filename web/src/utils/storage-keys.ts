// 本地存储键统一加应用前缀。本应用与提醒事项等应用都会跑在飞牛网关域下，
// 同域即共享同一 localStorage/sessionStorage：裸键名会互相覆盖——别的应用
// 写入的 token 会顶掉本应用的登录态，反过来也一样。加前缀后各写各的键，
// 互不干扰。旧裸键不再读取也不再删除（同域上无法分辨归属，删除可能误伤
// 其它应用的会话）。
const P = 'rental.'

export const SK = {
  token: `${P}token`,
  // 安全提示的「稍后再说」时间戳：也必须是带前缀的键——网关域下与兄弟应用
  // 共享 localStorage，裸键会互相覆盖。
  securityPromptDismissed: `${P}security_prompt_dismissed_at`,
  // 当前选中的台账（0.5.2 台账隔离）：存台账 id 的十进制字符串。
  // 同样必须带前缀：网关域下与兄弟应用共享 localStorage。
  currentLedger: `${P}current_ledger`,
  // 最近一次抄表使用的账期（YYYY-MM）：水电表常不在一处，先抄水再抄电，
  // 重开弹窗要停在上次抄的月份而不是退回系统当月（2026-10-31 粉丝反馈）。
  meterPeriod: `${P}meter_period`,
  // 自选导出字段按类型记住（键后缀：bills / rooms / tenants / meters / payments）。
  exportFieldsPrefix: `${P}export_fields.`,
} as const
