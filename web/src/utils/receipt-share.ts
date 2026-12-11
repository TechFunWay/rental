import { downloadTextFile } from './receipt-text'

export interface ShareReceiptTextInput {
  title: string
  text: string
  filename: string
}

export type ReceiptShareResult = 'shared-file' | 'shared-text' | 'downloaded' | 'cancelled' | 'failed'

type ShareNavigator = Navigator & {
  share?: (data?: ShareData) => Promise<void>
  canShare?: (data?: ShareData) => boolean
}

function abortError(error: unknown): boolean {
  return !!error && typeof error === 'object' && 'name' in error && (error as { name?: string }).name === 'AbortError'
}

/** 优先分享 TXT 文件，其次分享文本，最后下载；用户取消不视为失败。 */
export async function shareReceiptText(input: ShareReceiptTextInput): Promise<ReceiptShareResult> {
  const nav = navigator as ShareNavigator
  const file = new File(['\uFEFF' + input.text], input.filename, { type: 'text/plain;charset=utf-8' })

  if (nav.share) {
    try {
      if (!nav.canShare || nav.canShare({ title: input.title, files: [file] })) {
        await nav.share({ title: input.title, files: [file] })
        return 'shared-file'
      }
    } catch (error) {
      if (abortError(error)) return 'cancelled'
    }

    try {
      await nav.share({ title: input.title, text: input.text })
      return 'shared-text'
    } catch (error) {
      if (abortError(error)) return 'cancelled'
    }
  }

  try {
    downloadTextFile(input.filename, input.text)
    return 'downloaded'
  } catch {
    return 'failed'
  }
}
