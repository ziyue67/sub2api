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
}

const STORAGE_PREFIX = 'sub2api:image-task-pending:v1:'
export const PENDING_IMAGE_TASK_REQUEST_TTL_MS = 24 * 60 * 60_000
const MAX_RECORDS_PER_USER = 20

function storageKey(userId: number): string {
  return `${STORAGE_PREFIX}${userId}`
}

function validUserId(userId: unknown): userId is number {
  return typeof userId === 'number' && Number.isSafeInteger(userId) && userId > 0
}

function normalizeRecord(raw: unknown, userId: number, now: number): PendingImageTaskRequest | null {
  if (!raw || typeof raw !== 'object') return null
  const record = raw as Record<string, unknown>
  if (record.userId !== userId || !isValidImageTaskRequestKey(record.key)) return null
  if (record.surface !== 'studio' && record.surface !== 'creator') return null
  const createdAt = typeof record.createdAt === 'number' && Number.isFinite(record.createdAt) ? record.createdAt : NaN
  if (!Number.isFinite(createdAt) || now - createdAt > PENDING_IMAGE_TASK_REQUEST_TTL_MS) return null
  const normalized: PendingImageTaskRequest = { key: record.key, userId, surface: record.surface, createdAt }
  if (typeof record.sessionId === 'string' && record.sessionId) normalized.sessionId = record.sessionId
  if (typeof record.messageId === 'string' && record.messageId) normalized.messageId = record.messageId
  if (typeof record.taskId === 'number' && Number.isSafeInteger(record.taskId) && record.taskId > 0) normalized.taskId = record.taskId
  return normalized
}

function readRecords(userId: number, now = Date.now()): PendingImageTaskRequest[] {
  try {
    const raw = localStorage.getItem(storageKey(userId))
    if (!raw) return []
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    return parsed
      .map((item) => normalizeRecord(item, userId, now))
      .filter((item): item is PendingImageTaskRequest => item !== null)
  } catch {
    return []
  }
}

function writeRecords(userId: number, records: PendingImageTaskRequest[]): void {
  try {
    if (records.length === 0) {
      localStorage.removeItem(storageKey(userId))
      return
    }
    localStorage.setItem(storageKey(userId), JSON.stringify(records.slice(-MAX_RECORDS_PER_USER)))
  } catch {
    // Storage may be full or disabled; recovery then falls back to the task list.
  }
}

export function listPendingImageTaskRequests(userId: number | null | undefined, surface?: PendingImageTaskSurface): PendingImageTaskRequest[] {
  if (!validUserId(userId)) return []
  const records = readRecords(userId)
  return surface ? records.filter((record) => record.surface === surface) : records
}

export function rememberPendingImageTaskRequest(record: PendingImageTaskRequest): void {
  if (!validUserId(record.userId) || !isValidImageTaskRequestKey(record.key)) return
  // Re-normalize so only the whitelisted fields (never prompt text) are stored.
  const normalized = normalizeRecord(record, record.userId, Date.now())
  if (!normalized) return
  const records = readRecords(record.userId).filter((item) => item.key !== record.key)
  records.push(normalized)
  writeRecords(record.userId, records)
}

export function updatePendingImageTaskRequest(
  userId: number | null | undefined,
  key: string,
  patch: Pick<Partial<PendingImageTaskRequest>, 'taskId'>,
): void {
  if (!validUserId(userId)) return
  const records = readRecords(userId)
  const record = records.find((item) => item.key === key)
  if (!record) return
  Object.assign(record, patch)
  writeRecords(userId, records)
}

export function forgetPendingImageTaskRequest(userId: number | null | undefined, key: string | null | undefined): void {
  if (!validUserId(userId) || !key) return
  const records = readRecords(userId)
  const remaining = records.filter((item) => item.key !== key)
  if (remaining.length !== records.length) writeRecords(userId, remaining)
}

/** Forgets the records resolved by a task, matched by request key or by the confirmed task id. */
export function forgetPendingImageTaskRequestsForTask(
  userId: number | null | undefined,
  task: { id: number; client_request_id?: string },
): void {
  if (!validUserId(userId)) return
  const records = readRecords(userId)
  const remaining = records.filter((item) => item.taskId !== task.id && (!task.client_request_id || item.key !== task.client_request_id))
  if (remaining.length !== records.length) writeRecords(userId, remaining)
}
