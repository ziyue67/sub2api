import { describe, expect, it, vi } from 'vitest'
import type { ImageCreatorTask } from '@/api/imageCreator'
import {
  classifyImageTaskError,
  createImageTaskRequestKey,
  imageTaskBackoffDelayMs,
  isValidImageTaskRequestKey,
  submitImageTaskWithRetry,
} from '../imageTaskRequest'

const task = { id: 7, status: 'pending' } as ImageCreatorTask

describe('image task request keys', () => {
  it('generates keys the server accepts and that differ per generation', () => {
    const first = createImageTaskRequestKey()
    const second = createImageTaskRequestKey()
    expect(isValidImageTaskRequestKey(first)).toBe(true)
    expect(isValidImageTaskRequestKey(second)).toBe(true)
    expect(first).not.toBe(second)
  })

  it('rejects keys that are too short, too long or use other characters', () => {
    for (const key of ['short', 'a'.repeat(129), 'has space key', 'ключ-12345', 'a/b/c/d/e', 'k?x=1&y=2', 42, null]) {
      expect(isValidImageTaskRequestKey(key)).toBe(false)
    }
    expect(isValidImageTaskRequestKey('a'.repeat(128))).toBe(true)
  })
})

describe('classifyImageTaskError', () => {
  it('treats network errors, timeouts, 5xx and rate limits as transient', () => {
    expect(classifyImageTaskError({ status: 0, code: 'ECONNABORTED' }, 'poll')).toBe('transient')
    expect(classifyImageTaskError({ status: 0, code: 'ERR_NETWORK' }, 'submit')).toBe('transient')
    expect(classifyImageTaskError({ status: 502 }, 'poll')).toBe('transient')
    expect(classifyImageTaskError({ status: 429, reason: 'RATE_LIMITED' }, 'poll')).toBe('transient')
    expect(classifyImageTaskError({ status: 429, reason: 'RATE_LIMITED' }, 'submit')).toBe('transient')
    expect(classifyImageTaskError({ status: 503, code: 'TOKEN_REFRESH_UNAVAILABLE' }, 'poll')).toBe('transient')
    expect(classifyImageTaskError({ status: 409, reason: 'IDEMPOTENCY_IN_PROGRESS' }, 'submit')).toBe('transient')
  })

  it('keeps final answers final', () => {
    expect(classifyImageTaskError({ status: 429, reason: 'IMAGE_CREATOR_TASK_LIMIT_EXCEEDED' }, 'submit')).toBe('definitive')
    expect(classifyImageTaskError({ status: 409, reason: 'IDEMPOTENCY_KEY_CONFLICT' }, 'submit')).toBe('definitive')
    expect(classifyImageTaskError({ status: 400, reason: 'INVALID_PROMPT' }, 'submit')).toBe('definitive')
    expect(classifyImageTaskError({ status: 404 }, 'poll')).toBe('not_found')
    expect(classifyImageTaskError({ status: 401, code: 'TOKEN_REFRESH_FAILED' }, 'poll')).toBe('auth')
    expect(classifyImageTaskError({ code: 'ERR_CANCELED', name: 'CanceledError' }, 'poll')).toBe('canceled')
  })

  it('honors Retry-After when it exceeds the computed backoff', () => {
    expect(imageTaskBackoffDelayMs(1, 2500, 30_000)).toBe(2500)
    expect(imageTaskBackoffDelayMs(3, 2500, 30_000)).toBe(10_000)
    expect(imageTaskBackoffDelayMs(9, 2500, 30_000)).toBe(30_000)
    expect(imageTaskBackoffDelayMs(1, 2500, 30_000, 7000)).toBe(7000)
    expect(imageTaskBackoffDelayMs(1, 2500, 30_000, 24 * 3600_000)).toBe(5 * 60_000)
  })
})

describe('submitImageTaskWithRetry', () => {
  const sleep = vi.fn(async () => {})

  it('retries a lost response and returns the task the same key resolves to', async () => {
    const submit = vi.fn()
      .mockRejectedValueOnce({ status: 0, code: 'ECONNABORTED' })
      .mockResolvedValueOnce(task)
    const outcome = await submitImageTaskWithRetry(submit, { sleep })
    expect(outcome).toEqual({ kind: 'created', task })
    expect(submit).toHaveBeenCalledTimes(2)
  })

  it('waits for Retry-After before retrying a rate-limited submit', async () => {
    const waits: number[] = []
    const submit = vi.fn()
      .mockRejectedValueOnce({ status: 429, reason: 'RATE_LIMITED', retry_after_seconds: 9 })
      .mockResolvedValueOnce(task)
    await submitImageTaskWithRetry(submit, { sleep: async (ms) => { waits.push(ms) } })
    expect(waits).toEqual([9000])
  })

  it('reports a server rejection as rejected without retrying', async () => {
    const error = { status: 429, reason: 'IMAGE_CREATOR_TASK_LIMIT_EXCEEDED', message: 'limit' }
    const submit = vi.fn().mockRejectedValue(error)
    expect(await submitImageTaskWithRetry(submit, { sleep })).toEqual({ kind: 'rejected', error })
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it('treats a key conflict as unknown because a task already exists under the key', async () => {
    const submit = vi.fn().mockRejectedValue({ status: 409, reason: 'IDEMPOTENCY_KEY_CONFLICT', message: 'conflict' })
    expect((await submitImageTaskWithRetry(submit, { sleep })).kind).toBe('unknown')
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it('reports exhausted transient failures as unknown, never as failed', async () => {
    const submit = vi.fn().mockRejectedValue({ status: 503 })
    const outcome = await submitImageTaskWithRetry(submit, { sleep, maxAttempts: 3 })
    expect(outcome.kind).toBe('unknown')
    expect(submit).toHaveBeenCalledTimes(3)
  })

  it('stops retrying once the caller is gone', async () => {
    let alive = true
    const submit = vi.fn().mockImplementation(async () => {
      alive = false
      throw { status: 0 }
    })
    const outcome = await submitImageTaskWithRetry(submit, { sleep, shouldContinue: () => alive })
    expect(outcome.kind).toBe('unknown')
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it('treats an authentication failure after an attempt reached the server as unknown', async () => {
    const submit = vi.fn()
      .mockRejectedValueOnce({ status: 0 })
      .mockRejectedValueOnce({ status: 401, code: 'TOKEN_REFRESH_FAILED' })
    expect((await submitImageTaskWithRetry(submit, { sleep })).kind).toBe('unknown')
    const first = vi.fn().mockRejectedValueOnce({ status: 401, code: 'TOKEN_REFRESH_FAILED' })
    expect((await submitImageTaskWithRetry(first, { sleep })).kind).toBe('rejected')
  })
})
