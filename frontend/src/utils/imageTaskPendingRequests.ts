/**
 * Recovery records for image task submissions whose outcome is not yet known
 * to the page (response lost, page unloaded or component unmounted while the
 * submit was in flight).
 *
 * Records are bound to the account: they are stored under a per-user key and
 * each record repeats the user id, so after an account switch in the same
 * browser another account never sees or recovers them. Studio records are also
 * bound to the studio session and message they belong to. Records hold only
 * the request key and local ids, never the prompt.
 */
import { isValidImageTaskRequestKey } from './imageTaskRequest'

export type PendingImageTaskSurface = 'studio' | 'creator'

export interface PendingImageTaskRequest {
  key: string
  userId: number
  surface: PendingImageTaskSurface
  createdAt: number
  sessionId?: string
  messageId?: string
  /** Set once the server confirmed the task for this key. */
  taskId?: number
  /**
   * Set when the record left the active set (24 h TTL or the per-user cap)
   * before the server confirmed a terminal state. An expired record only
   * means this browser can no longer resolve it automatically; it is never
   * evidence that the server has no task for the key.
   */
  expiredAt?: number
}

const STORAGE_PREFIX = 'sub2api:image-task-pending:v1:'
export const PENDING_IMAGE_TASK_REQUEST_TTL_MS = 24 * 60 * 60_000
/** Expired records are kept as long as the server keeps tasks by default. */
export const EXPIRED_IMAGE_TASK_REQUEST_TTL_MS = 7 * 24 * 60 * 60_000
const MAX_RECORDS_PER_USER = 20
const MAX_EXPIRED_RECORDS_PER_USER = 20

interface StoredRecords {
  active: PendingImageTaskRequest[]
  expired: PendingImageTaskRequest[]
}

function storageKey(userId: number): string {
  return `${STORAGE_PREFIX}${userId}`
}

function validUserId(userId: unknown): userId is number {
  return typeof userId === 'number' && Number.isSafeInteger(userId) && userId > 0
}

function normalizeRecord(raw: unknown, userId: number): PendingImageTaskRequest | null {
  if (!raw || typeof raw !== 'object') return null
  const record = raw as Record<string, unknown>
  if (record.userId !== userId || !isValidImageTaskRequestKey(record.key)) return null
  if (record.surface !== 'studio' && record.surface !== 'creator') return null
  const createdAt = typeof record.createdAt === 'number' && Number.isFinite(record.createdAt) ? record.createdAt : NaN
  if (!Number.isFinite(createdAt)) return null
  const normalized: PendingImageTaskRequest = { key: record.key, userId, surface: record.surface, createdAt }
  if (typeof record.sessionId === 'string' && record.sessionId) normalized.sessionId = record.sessionId
  if (typeof record.messageId === 'string' && record.messageId) normalized.messageId = record.messageId
  if (typeof record.taskId === 'number' && Number.isSafeInteger(record.taskId) && record.taskId > 0) normalized.taskId = record.taskId
  if (typeof record.expiredAt === 'number' && Number.isFinite(record.expiredAt)) normalized.expiredAt = record.expiredAt
  return normalized
}

function readStored(userId: number, now = Date.now()): StoredRecords {
  const stored: StoredRecords = { active: [], expired: [] }
  let changed = false
  try {
    const raw = localStorage.getItem(storageKey(userId))
    if (!raw) return stored
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return stored
    for (const item of parsed) {
      const record = normalizeRecord(item, userId)
      if (!record) {
        changed = true
        continue
      }
      if (record.expiredAt === undefined && now - record.createdAt > PENDING_IMAGE_TASK_REQUEST_TTL_MS) {
        // Measured from the moment it actually expired, not from when it was read.
        record.expiredAt = record.createdAt + PENDING_IMAGE_TASK_REQUEST_TTL_MS
        changed = true
      }
      if (record.expiredAt === undefined) {
        stored.active.push(record)
      } else if (now - record.expiredAt <= EXPIRED_IMAGE_TASK_REQUEST_TTL_MS) {
        stored.expired.push(record)
      } else {
        changed = true
      }
    }
  } catch {
    return stored
  }
  if (changed) writeStored(userId, stored, now)
  return stored
}

function writeStored(userId: number, stored: StoredRecords, now = Date.now()): void {
  const active = stored.active.slice()
  const expired = stored.expired.slice()
  // Records pushed out by the cap become expired records, not silently lost.
  while (active.length > MAX_RECORDS_PER_USER) {
    const evicted = active.shift()!
    expired.push({ ...evicted, expiredAt: now })
  }
  const records = [...expired.slice(-MAX_EXPIRED_RECORDS_PER_USER), ...active]
  try {
    if (records.length === 0) {
      localStorage.removeItem(storageKey(userId))
      return
    }
    localStorage.setItem(storageKey(userId), JSON.stringify(records))
  } catch {
    // Storage may be full or disabled; recovery then falls back to the task list.
  }
}

/** Active records: the outcome is still being resolved by this browser. */
export function listPendingImageTaskRequests(userId: number | null | undefined, surface?: PendingImageTaskSurface): PendingImageTaskRequest[] {
  if (!validUserId(userId)) return []
  const records = readStored(userId).active
  return surface ? records.filter((record) => record.surface === surface) : records
}

/** Records that expired locally before the server confirmed a terminal state. */
export function listExpiredPendingImageTaskRequests(userId: number | null | undefined, surface?: PendingImageTaskSurface): PendingImageTaskRequest[] {
  if (!validUserId(userId)) return []
  const records = readStored(userId).expired
  return surface ? records.filter((record) => record.surface === surface) : records
}

export function rememberPendingImageTaskRequest(record: PendingImageTaskRequest): void {
  if (!validUserId(record.userId) || !isValidImageTaskRequestKey(record.key)) return
  // Re-normalize so only the whitelisted fields (never prompt text) are stored.
  const normalized = normalizeRecord(record, record.userId)
  if (!normalized) return
  delete normalized.expiredAt
  const stored = readStored(record.userId)
  stored.active = stored.active.filter((item) => item.key !== record.key)
  stored.expired = stored.expired.filter((item) => item.key !== record.key)
  stored.active.push(normalized)
  writeStored(record.userId, stored)
}

export function updatePendingImageTaskRequest(
  userId: number | null | undefined,
  key: string,
  patch: Pick<Partial<PendingImageTaskRequest>, 'taskId'>,
): void {
  if (!validUserId(userId)) return
  const stored = readStored(userId)
  const record = [...stored.active, ...stored.expired].find((item) => item.key === key)
  if (!record) return
  Object.assign(record, patch)
  writeStored(userId, stored)
}

/**
 * Removes a record. Callers do this only with server evidence (a task returned
 * for the key, or an explicit rejection of the submission), when the local
 * message the record belongs to no longer exists, or on an explicit user
 * dismissal of an expired record.
 */
export function forgetPendingImageTaskRequest(userId: number | null | undefined, key: string | null | undefined): void {
  if (!validUserId(userId) || !key) return
  const stored = readStored(userId)
  const active = stored.active.filter((item) => item.key !== key)
  const expired = stored.expired.filter((item) => item.key !== key)
  if (active.length !== stored.active.length || expired.length !== stored.expired.length) {
    writeStored(userId, { active, expired })
  }
}

/** Forgets the records resolved by a task, matched by request key or by the confirmed task id. */
export function forgetPendingImageTaskRequestsForTask(
  userId: number | null | undefined,
  task: { id: number; client_request_id?: string },
): void {
  if (!validUserId(userId)) return
  const stored = readStored(userId)
  const resolved = (item: PendingImageTaskRequest) =>
    item.taskId === task.id || (!!task.client_request_id && item.key === task.client_request_id)
  const active = stored.active.filter((item) => !resolved(item))
  const expired = stored.expired.filter((item) => !resolved(item))
  if (active.length !== stored.active.length || expired.length !== stored.expired.length) {
    writeStored(userId, { active, expired })
  }
}
