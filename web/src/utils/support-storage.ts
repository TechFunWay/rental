export const SUPPORT_STORAGE_KEYS = {
  supportedVersion: 'rental.donate_supported_version',
  dismissedStart: 'rental.donate_dismissed_start',
  dismissedVersion: 'rental.donate_dismissed_version',
  permanentSuppressed: 'rental.donate_permanent_suppressed',
  autoPromptVersion: 'rental.donate_auto_prompt_version',
  bannerDismissedVersion: 'rental.donate_banner_dismissed_version',
  updateDismissed: 'rental.update_banner_dismissed',
} as const

export const PROVABLE_RENTAL_LEGACY_KEYS = ['rental.donate_prompt_dismissed'] as const

export function readSupportVersion(storage: Pick<Storage, 'getItem'>): string {
  return storage.getItem(SUPPORT_STORAGE_KEYS.supportedVersion) || ''
}
