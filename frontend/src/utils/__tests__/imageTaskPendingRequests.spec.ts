import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  PENDING_IMAGE_TASK_REQUEST_TTL_MS,
  forgetPendingImageTaskRequest,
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

  it('records the confirmed task and forgets resolved or expired requests', () => {
    vi.useFakeTimers()
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 3, surface: 'creator', createdAt: Date.now() })
    rememberPendingImageTaskRequest({ key: KEY_B, userId: 3, surface: 'studio', createdAt: Date.now() })
    updatePendingImageTaskRequest(3, KEY_A, { taskId: 41 })
    expect(listPendingImageTaskRequests(3, 'creator')).toEqual([expect.objectContaining({ key: KEY_A, taskId: 41 })])
    forgetPendingImageTaskRequest(3, KEY_A)
    expect(listPendingImageTaskRequests(3).map((record) => record.key)).toEqual([KEY_B])
    vi.advanceTimersByTime(PENDING_IMAGE_TASK_REQUEST_TTL_MS + 1)
    expect(listPendingImageTaskRequests(3)).toEqual([])
  })

  it('stores no prompt text', () => {
    rememberPendingImageTaskRequest({ key: KEY_A, userId: 4, surface: 'studio', createdAt: Date.now(), ...({ prompt: 'secret prompt' } as object) })
    expect(localStorage.getItem('sub2api:image-task-pending:v1:4')).not.toContain('secret')
  })
})
