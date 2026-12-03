import test from 'node:test'
import assert from 'node:assert/strict'
import { coveredDateRange, coveredPeriodText } from '../src/utils/cycle.ts'
import { PROVABLE_RENTAL_LEGACY_KEYS, SUPPORT_STORAGE_KEYS, readSupportVersion } from '../src/utils/support-storage.ts'

test('non-anchor bill renders its persisted single-month coverage', () => {
  assert.equal(coveredPeriodText('2026-02', 'quarterly', '2026-02'), '2026-02')
  assert.equal(coveredDateRange('2026-02', 'annual', '2026-02'), '2026-02-01 至 2026-02-28')
  assert.equal(coveredPeriodText('2026-01', 'quarterly', '2026-03'), '2026-01 ~ 2026-03')
})

test('support keys are namespaced and unknown bare keys are never trusted', () => {
  for (const key of Object.values(SUPPORT_STORAGE_KEYS)) assert.match(key, /^rental\./)
  assert.ok(PROVABLE_RENTAL_LEGACY_KEYS.every((key) => key.startsWith('rental.')))
  const values = new Map([['donate_supported_version', '9.9.9'], [SUPPORT_STORAGE_KEYS.supportedVersion, '0.7.8']])
  assert.equal(readSupportVersion({ getItem: (key) => values.get(key) ?? null }), '0.7.8')
  values.delete(SUPPORT_STORAGE_KEYS.supportedVersion)
  assert.equal(readSupportVersion({ getItem: (key) => values.get(key) ?? null }), '')
})
