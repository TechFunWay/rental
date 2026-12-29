import type { ReceiptEntry } from '../api/rental'
import type { BillTemplatePaper } from './receiptPaper'

export function billPdfFilename(entry: ReceiptEntry): string {
  const bill = entry.bill
  const community = (bill.community || '').trim()
  const room = (bill.room_no || bill.room_label || '未命名房源').trim()
  const period = (bill.period || '未注明月份').trim()
  const raw = [community, room, period].filter(Boolean).join('-')
  return `${sanitizeFilename(raw) || '账单'}.pdf`
}

export function sanitizeFilename(value: string): string {
  return value
    .replace(/[<>:"/\\|?*\u0000-\u001F]/g, '_')
    .replace(/\s+/g, ' ')
    .replace(/[. ]+$/g, '')
    .slice(0, 120)
}

export async function elementToPdfBlob(element: HTMLElement, paper: BillTemplatePaper = 'a4'): Promise<Blob> {
  const { default: html2pdf } = await import('html2pdf.js')
  await document.fonts?.ready
  // PDF 一律白底深字。html2canvas 不走 @media print 的强制白底规则，暗色主题下
  // 直接截会把深色卡片 + 白字印进 PDF——抓图前临时摘掉 .dark，结束恢复。
  const root = document.documentElement
  const wasDark = root.classList.contains('dark')
  if (wasDark) root.classList.remove('dark')
  try {
    return await html2pdf().set({
      margin: 0,
      filename: 'bill.pdf',
      image: { type: 'jpeg', quality: 0.98 },
      // 画布宽度与 PDF 纸张同口径：A4=794px、A5=559px（96dpi）。
      html2canvas: { scale: 2, useCORS: true, backgroundColor: '#ffffff', logging: false, windowWidth: element.offsetWidth || 794 },
      jsPDF: { unit: 'mm', format: paper === 'a5' ? 'a5' : 'a4', orientation: 'portrait' },
    }).from(element).outputPdf('blob')
  } finally {
    if (wasDark) root.classList.add('dark')
  }
}

export function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.appendChild(link)
  link.click()
  link.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 30000)
}
