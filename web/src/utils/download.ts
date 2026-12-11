import request from '../api/request'

interface SaveFileHandle {
  createWritable: () => Promise<{
    write: (data: Blob) => Promise<void>
    close: () => Promise<void>
    abort?: () => Promise<void>
  }>
}

const XLSX_MIME = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'

type SaveFilePickerWindow = Window & {
  showSaveFilePicker?: (options?: {
    suggestedName?: string
    types?: Array<{ description: string; accept: Record<string, string[]> }>
  }) => Promise<SaveFileHandle>
}

export interface DownloadOptions {
  suggestedName?: string
  mimeType?: string
}

function isAbortError(error: unknown) {
  return !!error && typeof error === 'object' && 'name' in error && error.name === 'AbortError'
}

function contentDispositionFilename(header: unknown) {
  const cd = typeof header === 'string' ? header : ''
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(cd)
  if (encoded) {
    try {
      return decodeURIComponent(encoded[1])
    } catch {
      return encoded[1]
    }
  }
  const plain = /filename="([^"]+)"/i.exec(cd)
  return plain?.[1] || ''
}

function fallbackDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  anchor.style.display = 'none'
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export async function downloadWithSavePicker(url: string, options: DownloadOptions = {}) {
  const suggestedName = options.suggestedName || 'download.csv'
  const mimeType = options.mimeType || 'text/csv'
  const isXlsx = mimeType === XLSX_MIME
  const extension = isXlsx ? '.xlsx' : mimeType === 'text/csv' ? '.csv' : ''
  const saveWindow = window as SaveFilePickerWindow

  if (saveWindow.showSaveFilePicker && window.isSecureContext) {
    let handle: SaveFileHandle | null = null
    try {
      // 必须在点击用户手势内先弹保存框；等待网络请求后会丢失 transient activation。
      handle = await saveWindow.showSaveFilePicker({
        suggestedName,
        types: [{ description: isXlsx ? 'Excel 文件' : 'CSV 文件', accept: { [mimeType]: [extension] } }],
      })
    } catch (error) {
      if (isAbortError(error)) return
      // 权限策略、iframe 或浏览器拒绝时回退到普通下载。
    }

    if (handle) {
      const response = await request.get<Blob>(url, { responseType: 'blob' })
      const writable = await handle.createWritable()
      try {
        await writable.write(response.data)
        await writable.close()
      } catch (error) {
        try {
          await writable.abort?.()
        } catch {
          // 保留原始写入错误。
        }
        throw error
      }
      return
    }
  }

  const response = await request.get<Blob>(url, { responseType: 'blob' })
  const filename = contentDispositionFilename(response.headers['content-disposition']) || suggestedName
  fallbackDownload(response.data, filename)
}
