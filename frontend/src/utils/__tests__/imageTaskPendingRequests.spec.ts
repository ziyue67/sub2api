import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  EXPIRED_IMAGE_TASK_REQUEST_TTL_MS,
  PENDING_IMAGE_TASK_REQUEST_TTL_MS,
  forgetPendingImageTaskRequest,
  forgetPendingImageTaskRequestsForTask,
  listExpiredPendingImageTaskRequests,
  listPendingImageTaskRequests,
  rememberPendingImageTaskRequest,
  updatePendingImageTaskRequest,
} from '../imageTaskPendingRequests'

const KEY_A = 'img-11111111-1111-4111-8111-111111111111'
const KEY_B = 'img-22222222-2222-4222-8222-222222222222'

describe('pending image task requests', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => vi.useRealTimers())

  it('is bound to the account that made the request', () => {
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 1, surface: 'studio', createdAt: Date.now(), sessionId: 's1', messageId: 'm1' })
    expect(listPendingImageTaskRequests(1, 'studio')).toHaveLength(1)
    expect(listPendingImageTaskRequests(2)).toEqual([])
    expect(listPendingImageTaskRequests(null)).toEqual([])
    // Another account cannot update or remove it either.
    updatePendingImageTaskRequest(2, KEY_A, { taskId: 9 })
    forgetPendingImageTaskRequest(2, KEY_A)
    expect(listPendingImageTaskRequests(1)[0]).toMatchObject({ key: KEY_A, userId: 1, messageId: 'm1' })
    expect(listPendingImageTaskRequests(1)[0].taskId).toBeUndefined()
  })

  it('ignores records whose embedded owner does not match the storage scope', () => {
    localStorage.setItem('sub2api:image-task-pending:v1:2', JSON.stringify([
      { key: KEY_A, userId: 1, surface: 'studio', createdAt: Date.now() },
      { key: 'bad key', userId: 2, surface: 'studio', createdAt: Date.now() },
      { key: KEY_B, userId: 2, surface: 'creator', createdAt: Date.now() },
    ]))
    expect(listPendingImageTaskRequests(2).map((record) => record.key)).toEqual([KEY_B])
  })

  it('records the confirmed task and forgets requests resolved by the server', () => {
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 3, surface: 'creator', createdAt: Date.now() })
    rememberPendingImageTaskRequest({ key: KEY_B, userId: 3, surface: 'studio', createdAt: Date.now() })
    updatePendingImageTaskRequest(3, KEY_A, { taskId: 41 })
    expect(listPendingImageTaskRequests(3, 'creator')).toEqual([expect.objectContaining({ key: KEY_A, taskId: 41 })])
    forgetPendingImageTaskRequestsForTask(3, { id: 41 })
    expect(listPendingImageTaskRequests(3).map((record) => record.key)).toEqual([KEY_B])
  })

  it('turns a record that outlives the TTL into an expired record that keeps its key', () => {
    vi.useFakeTimers()
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 3, surface: 'creator', createdAt: Date.now() })
    vi.advanceTimersByTime(PENDING_IMAGE_TASK_REQUEST_TTL_MS + 1)
    expect(listPendingImageTaskRequests(3)).toEqual([])
    expect(listExpiredPendingImageTaskRequests(3, 'creator')).toEqual([
      expect.objectContaining({ key: KEY_A, expiredAt: expect.any(Number) }),
    ])
    // A late server confirmation still resolves it.
    forgetPendingImageTaskRequestsForTask(3, { id: 7, client_request_id: KEY_A })
    expect(listExpiredPendingImageTaskRequests(3)).toEqual([])
  })

  it('keeps records pushed out by the per-user cap as expired instead of dropping them', () => {
    const keys = Array.from({ length: 21 }, (_, index) => `img-cap-${String(index).padStart(4, '0')}`)
    for (const key of keys) {
      rememberPendingImageTaskRequest({ key, userId: 5, surface: 'studio', createdAt: Date.now() })
    }
    expect(listPendingImageTaskRequests(5)).toHaveLength(20)
    expect(listPendingImageTaskRequests(5).map((record) => record.key)).not.toContain(keys[0])
    expect(listExpiredPendingImageTaskRequests(5)).toEqual([expect.objectContaining({ key: keys[0] })])
  })

  it('drops expired records only after the server retention window or by explicit removal', () => {
    vi.useFakeTimers()
    rememberPendingImageTaskRequest({ key: KEY_B, userId: 6, surface: 'studio', createdAt: Date.now() })
    vi.advanceTimersByTime(PENDING_IMAGE_TASK_REQUEST_TTL_MS + 1)
    expect(listExpiredPendingImageTaskRequests(6)).toHaveLength(1)
    vi.advanceTimersByTime(EXPIRED_IMAGE_TASK_REQUEST_TTL_MS - 1000)
    expect(listExpiredPendingImageTaskRequests(6)).toHaveLength(1)
    forgetPendingImageTaskRequest(6, KEY_B)
    expect(listExpiredPendingImageTaskRequests(6)).toEqual([])
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 6, surface: 'studio', createdAt: Date.now() })
    vi.advanceTimersByTime(PENDING_IMAGE_TASK_REQUEST_TTL_MS + EXPIRED_IMAGE_TASK_REQUEST_TTL_MS + 2000)
    expect(listExpiredPendingImageTaskRequests(6)).toEqual([])
  })

  it('stores no prompt text', () => {
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 4, surface: 'studio', createdAt: Date.now(), ...({ prompt: 'secret prompt' } as object) })
    expect(localStorage.getItem('sub2api:image-task-pending:v1:4')).not.toContain('secret')
  })
})
