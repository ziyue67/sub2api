/**
 * Submission identity and error classification for image creator tasks.
 *
 * A request key (sent as `Idempotency-Key`) is generated once per user-initiated
 * generation and reused for every retry of that generation. The server stores
 * it per user, so a retry after a timeout or lost response returns the original
 * task instead of creating (and billing) a second one.
 */
import type { ImageCreatorTask } from '@/api/imageCreator'

/** Mirrors the server rule: 8-128 characters from [A-Za-z0-9._:-]. */
const IMAGE_TASK_REQUEST_KEY_PATTERN = /^[A-Za-z0-9._:-]{8,128}$/

export function isValidImageTaskRequestKey(value: unknown): value is string {
  return typeof value === 'string' && IMAGE_TASK_REQUEST_KEY_PATTERN.test(value)
}

export function createImageTaskRequestKey(): string {
  const cryptoRef = globalThis.crypto
  if (cryptoRef && typeof cryptoRef.randomUUID === 'function') {
    return `img-${cryptoRef.randomUUID()}`
  }
  const bytes = new Uint8Array(16)
  if (cryptoRef && typeof cryptoRef.getRandomValues === 'function') {
    cryptoRef.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  }
  return `img-${Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')}`
}

export type ImageTaskErrorKind =
  /** The request was aborted locally; nothing to report. */
  | 'canceled'
  /** Network error, timeout, 429, 5xx or a temporarily unavailable session refresh. */
  | 'transient'
  /** The server answered with a final error for this request. */
  | 'definitive'
  /** The task is not visible to the current user (deleted, expired or another account). */
  | 'not_found'
  /** The session is gone; the state cannot be observed with the current credentials. */
  | 'auth'

export type ImageTaskRequestPhase = 'submit' | 'poll'

interface StructuredApiError {
  status?: number
  code?: unknown
  reason?: unknown
  message?: unknown
  name?: unknown
  retry_after_seconds?: unknown
}

function asApiError(error: unknown): StructuredApiError {
  return error && typeof error === 'object' ? (error as StructuredApiError) : {}
}

function errorTag(error: StructuredApiError): string {
  if (typeof error.reason === 'string' && error.reason) return error.reason
  return typeof error.code === 'string' ? error.code : ''
}

export function classifyImageTaskError(error: unknown, phase: ImageTaskRequestPhase): ImageTaskErrorKind {
  const apiError = asApiError(error)
  const tag = errorTag(apiError)
  if (apiError.code === 'ERR_CANCELED' || apiError.name === 'CanceledError' || apiError.name === 'AbortError') {
    return 'canceled'
  }
  if (tag === 'TOKEN_REFRESH_UNAVAILABLE') return 'transient'
  if (tag === 'AUTH_SESSION_CHANGED' || tag === 'TOKEN_REFRESH_FAILED') return 'auth'
  const status = typeof apiError.status === 'number' ? apiError.status : 0
  if (status === 0) return 'transient'
  if (status === 401 || status === 403) return 'auth'
  if (status === 404) return phase === 'poll' ? 'not_found' : 'definitive'
  if (status === 429) {
    // The active-task limit is a final answer for a create; the panel rate
    // limiter (and any other 429) is transient.
    return phase === 'submit' && tag === 'IMAGE_CREATOR_TASK_LIMIT_EXCEEDED' ? 'definitive' : 'transient'
  }
  if (status === 409 && tag === 'IDEMPOTENCY_IN_PROGRESS') return 'transient'
  if (status === 408 || status === 425 || status >= 500) return 'transient'
  return 'definitive'
}

export function retryAfterMsFromError(error: unknown): number | undefined {
  const value = asApiError(error).retry_after_seconds
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return undefined
  return value * 1000
}

export function imageTaskErrorMessage(error: unknown): string {
  const message = asApiError(error).message
  return typeof message === 'string' ? message : ''
}

/** Upper bound for honoring a server Retry-After hint. */
export const IMAGE_TASK_MAX_RETRY_AFTER_MS = 5 * 60_000

/**
 * Exponential backoff with a cap. A Retry-After hint is honored (bounded by
 * IMAGE_TASK_MAX_RETRY_AFTER_MS) when it is longer than the computed delay.
 */
export function imageTaskBackoffDelayMs(failures: number, baseMs: number, maxMs: number, retryAfterMs?: number): number {
  const exponent = Math.max(0, Math.min(failures - 1, 16))
  const computed = Math.min(maxMs, baseMs * 2 ** exponent)
  if (retryAfterMs === undefined) return computed
  return Math.max(computed, Math.min(retryAfterMs, IMAGE_TASK_MAX_RETRY_AFTER_MS))
}

export type ImageTaskSubmitOutcome =
  | { kind: 'created'; task: ImageCreatorTask }
  /**
   * The server answered this submission with a final error, so the key did
   * not create a task (a key that already holds a task is replayed, never
   * rejected).
   */
  | { kind: 'rejected'; error: unknown }
  /** Retries were exhausted or stopped: the task may or may not exist. */
  | { kind: 'unknown'; error: unknown }

export interface ImageTaskSubmitRetryOptions {
  maxAttempts?: number
  baseDelayMs?: number
  maxDelayMs?: number
  /** Returning false stops further attempts (for example after unmount). */
  shouldContinue?: () => boolean
  sleep?: (ms: number) => Promise<void>
}

const defaultSleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

/**
 * Submits with bounded retries on transient failures. Every attempt must reuse
 * the same request key, which makes retrying safe: a submission that reached
 * the server is returned instead of duplicated.
 */
export async function submitImageTaskWithRetry(
  submit: (attempt: number) => Promise<ImageCreatorTask>,
  options: ImageTaskSubmitRetryOptions = {},
): Promise<ImageTaskSubmitOutcome> {
  const maxAttempts = Math.max(1, options.maxAttempts ?? 3)
  const baseDelayMs = options.baseDelayMs ?? 1500
  const maxDelayMs = options.maxDelayMs ?? 30_000
  const sleep = options.sleep ?? defaultSleep
  const shouldContinue = options.shouldContinue ?? (() => true)
  let lastError: unknown = null
  for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
    try {
      return { kind: 'created', task: await submit(attempt) }
    } catch (error) {
      lastError = error
      const kind = classifyImageTaskError(error, 'submit')
      // A conflict means a task already exists under this key: its state is
      // unconfirmed, not failed, and the key stays resolvable by lookup.
      if (errorTag(asApiError(error)) === 'IDEMPOTENCY_KEY_CONFLICT') return { kind: 'unknown', error }
      if (kind === 'definitive') return { kind: 'rejected', error }
      // A first attempt rejected by authentication never reached the handler.
      if (kind === 'auth') return attempt === 1 ? { kind: 'rejected', error } : { kind: 'unknown', error }
      if (kind === 'canceled') return { kind: 'unknown', error }
      if (attempt >= maxAttempts || !shouldContinue()) return { kind: 'unknown', error }
      await sleep(imageTaskBackoffDelayMs(attempt, baseDelayMs, maxDelayMs, retryAfterMsFromError(error)))
      if (!shouldContinue()) return { kind: 'unknown', error }
    }
  }
  return { kind: 'unknown', error: lastError }
}

export function isTerminalImageTaskStatus(status: unknown): boolean {
  return status === 'succeeded' || status === 'failed' || status === 'canceled'
}
