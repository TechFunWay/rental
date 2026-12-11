import type { ReceiptEntry } from '../api/rental'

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

export async function elementToPdfBlob(element: HTMLElement): Promise<Blob> {
  const { default: html2pdf } = await import('html2pdf.js')
  await document.fonts?.ready
  return await html2pdf().set({
    margin: 0,
    filename: 'bill.pdf',
    image: { type: 'jpeg', quality: 0.98 },
    html2canvas: { scale: 2, useCORS: true, backgroundColor: '#ffffff', logging: false },
    jsPDF: { unit: 'mm', format: 'a4', orientation: 'portrait' },
  }).from(element).outputPdf('blob')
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
