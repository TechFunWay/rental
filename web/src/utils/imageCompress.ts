// 图片上传前的统一压缩工具（2026-12-26 粉丝反馈）。
//
// 所有图片上传入口共用同一套压缩口径：默认开启「标准」档（长边 1600px、JPEG 质量 82%），
// 既能把手机原图从几 MB 压到几百 KB，又保证合同、押金单、证件与表盘数字清晰可读。
// 管理员可在「系统配置 → 图片上传：自动压缩与清晰度」里关闭压缩或切换档位。
// PDF、GIF（可能带动画）与解码失败的图片一律原样上传；压完反而更大时也保留原图。

export type ImageCompressLevel = 'high' | 'standard' | 'compact'

export interface ImageCompressConfig {
  enabled: boolean
  level: ImageCompressLevel
}

interface CompressProfile {
  maxSide: number
  quality: number
}

export const DEFAULT_IMAGE_COMPRESS_CONFIG: ImageCompressConfig = {
  enabled: true,
  level: 'standard',
}

const PROFILES: Record<ImageCompressLevel, CompressProfile> = {
  high: { maxSide: 1920, quality: 0.88 },
  standard: { maxSide: 1600, quality: 0.82 },
  compact: { maxSide: 1280, quality: 0.72 },
}

// 已处理过的文件不再二次压缩（例如凭证组件先压缩校验大小，接口层又会兜底调用）。
const processedFiles = new WeakSet<File>()
// 小于 180KB 的图片已经足够小，跳过重编码，避免无意义的清晰度损失。
const SKIP_BELOW_BYTES = 180 * 1024

let currentConfig: ImageCompressConfig = { ...DEFAULT_IMAGE_COMPRESS_CONFIG }

function normalizeLevel(raw: unknown): ImageCompressLevel {
  return raw === 'high' || raw === 'compact' || raw === 'standard' ? raw : 'standard'
}

/** 由业务配置 store 在加载 / 保存后写入，接口层上传时直接读取。 */
export function applyImageUploadConfig(value: unknown): ImageCompressConfig {
  const raw = value && typeof value === 'object' ? value as Record<string, unknown> : {}
  currentConfig = {
    enabled: raw.enabled !== false,
    level: normalizeLevel(raw.level),
  }
  return { ...currentConfig }
}

export function resetImageUploadConfig(): ImageCompressConfig {
  currentConfig = { ...DEFAULT_IMAGE_COMPRESS_CONFIG }
  return { ...currentConfig }
}

export function getImageUploadConfig(): ImageCompressConfig {
  return { ...currentConfig }
}

function isCompressibleImage(file: File): boolean {
  const type = (file.type || '').toLowerCase()
  if (!type.startsWith('image/')) return false
  // GIF 可能是动图，转成 JPEG 会丢动画；SVG 是矢量图，不走栅格压缩。
  if (type === 'image/gif' || type === 'image/svg+xml') return false
  return true
}

function jpegFileName(name: string): string {
  const trimmed = (name || '').trim() || 'image'
  if (/\.(jpe?g)$/i.test(trimmed)) return trimmed
  const dot = trimmed.lastIndexOf('.')
  const stem = dot > 0 ? trimmed.slice(0, dot) : trimmed
  return `${stem || 'image'}.jpg`
}

async function loadBitmap(file: File): Promise<ImageBitmap> {
  try {
    return await createImageBitmap(file, { imageOrientation: 'from-image' })
  } catch {
    // 旧浏览器不支持 options 时退回默认解码。
    return await createImageBitmap(file)
  }
}

function canvasToJpeg(canvas: HTMLCanvasElement, quality: number): Promise<Blob | null> {
  return new Promise((resolve) => {
    try {
      canvas.toBlob(resolve, 'image/jpeg', quality)
    } catch {
      resolve(null)
    }
  })
}

/**
 * 压缩单张图片；任何失败或无收益场景都回退原文件，不阻断上传。
 */
export async function compressImageFile(file: File, config?: ImageCompressConfig): Promise<File> {
  if (processedFiles.has(file)) return file
  const effective = config || currentConfig
  const markProcessed = (result: File) => {
    processedFiles.add(result)
    return result
  }

  if (!effective.enabled || !isCompressibleImage(file) || file.size <= SKIP_BELOW_BYTES) {
    return markProcessed(file)
  }

  const profile = PROFILES[normalizeLevel(effective.level)]
  let bitmap: ImageBitmap | null = null
  try {
    bitmap = await loadBitmap(file)
    if (!bitmap.width || !bitmap.height) return markProcessed(file)

    const scale = Math.min(1, profile.maxSide / Math.max(bitmap.width, bitmap.height))
    const width = Math.max(1, Math.round(bitmap.width * scale))
    const height = Math.max(1, Math.round(bitmap.height * scale))
    const canvas = document.createElement('canvas')
    canvas.width = width
    canvas.height = height
    const ctx = canvas.getContext('2d')
    if (!ctx) return markProcessed(file)
    // 透明 PNG 转 JPEG 时铺白底，避免透明区域变黑。
    ctx.fillStyle = '#ffffff'
    ctx.fillRect(0, 0, width, height)
    ctx.drawImage(bitmap, 0, 0, width, height)

    const blob = await canvasToJpeg(canvas, profile.quality)
    if (!blob || blob.size >= file.size) return markProcessed(file)
    const result = new File([blob], jpegFileName(file.name), {
      type: 'image/jpeg',
      lastModified: file.lastModified || Date.now(),
    })
    return markProcessed(result)
  } catch {
    return markProcessed(file)
  } finally {
    bitmap?.close()
  }
}

/** 批量压缩，按顺序处理以控制手机端同时解码多张大图的内存峰值。 */
export async function compressImageFiles(files: File[], config?: ImageCompressConfig): Promise<File[]> {
  if (!files.length) return files
  const effective = config || currentConfig
  if (!effective.enabled) return files
  const out: File[] = []
  for (const file of files) {
    try {
      out.push(await compressImageFile(file, effective))
    } catch {
      out.push(file)
    }
  }
  return out
}
