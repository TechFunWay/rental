// utils/bill-template.ts — 账单模板工具公共入口（保持既有导入路径稳定）。
//
// 实现按职责拆分，避免单文件堆成「字段目录 + 渲染 + 清洗 + 示例数据」的大杂烩：
//   - bill-template-defs.ts：字段目录、占位符协议、示例版式、空正文判断；
//   - bill-template-sanitize.ts：客户端白名单清洗（与服务端同口径）；
//   - bill-template-render.ts：字段取值、明细表与单据 HTML/纯文本渲染。
export * from './bill-template-defs'
export * from './bill-template-sanitize'
export * from './bill-template-render'
