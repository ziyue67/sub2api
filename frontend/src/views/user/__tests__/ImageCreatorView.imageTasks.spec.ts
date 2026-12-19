import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

const mocks = vi.hoisted(() => ({
  createImageTask: vi.fn(),
  getImageTask: vi.fn(),
  listImageTasks: vi.fn(),
  findImageTaskByRequestKey: vi.fn(),
  downloadImageFile: vi.fn(),
  listKeys: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
  auth: { user: { id: 1 } as { id: number } | null },
}))

vi.mock('@/api/imageCreator', () => ({
  createImageTask: mocks.createImageTask,
  getImageTask: mocks.getImageTask,
  listImageTasks: mocks.listImageTasks,
  findImageTaskByRequestKey: mocks.findImageTaskByRequestKey,
  downloadImageFile: mocks.downloadImageFile,
}))
vi.mock('@/api', () => ({ keysAPI: { list: mocks.listKeys } }))
vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError: mocks.showError, showWarning: mocks.showWarning, showSuccess: mocks.showSuccess, showInfo: mocks.showInfo }),
  useAuthStore: () => mocks.auth,
}))
vi.mock('@/utils/apiKeyCapabilities', () => ({
  apiKeySupportsOpenAI: () => true,
  apiKeySupportsOpenAIImageGeneration: () => true,
  primaryAPIKeyImageGroupName: () => 'image',
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/Select.vue', () => ({ default: { props: ['modelValue', 'options'], template: '<div />' } }))
vi.mock('@/components/common/EmptyState.vue', () => ({ default: { template: '<div><slot name="icon" /></div>' } }))
vi.mock('@/components/icons/Icon.vue', () => ({ default: { template: '<i />' } }))

import ImageCreatorView from '../ImageCreatorView.vue'

const PENDING_PREFIX = 'sub2api:image-task-pending:v1:'

function task(id: number, status: string, extra: Record<string, unknown> = {}) {
  return { id, status, prompt: 'p', images: [], created_at: new Date().toISOString(), ...extra }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

async function mountView(): Promise<VueWrapper> {
  const wrapper = mount(ImageCreatorView)
  await flushPromises()
  return wrapper
}

async function generate(wrapper: VueWrapper): Promise<void> {
  await wrapper.get('textarea').setValue('a lighthouse at dawn')
  await wrapper.get('button.btn-primary').trigger('click')
}

function pendingRecords(userId: number): Array<Record<string, unknown>> {
  return JSON.parse(localStorage.getItem(`${PENDING_PREFIX}${userId}`) || '[]')
}

function generateFailedShown(): boolean {
  return mocks.showError.mock.calls.some(([message]) => message === 'imageCreator.generateFailed')
}

describe('ImageCreatorView image task state', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
    localStorage.clear()
    mocks.auth.user = { id: 1 }
    mocks.listKeys.mockResolvedValue({ items: [{ id: 7, name: 'k', key: 'sk-k', status: 'active' }] })
    mocks.listImageTasks.mockResolvedValue({ tasks: [], images: [] })
    mocks.downloadImageFile.mockResolvedValue(new Blob(['x']))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('retries a timed-out submit with the same key and survives single 5xx and 429 poll errors', async () => {
    mocks.createImageTask
      .mockRejectedValueOnce({ status: 0, code: 'ECONNABORTED', message: 'timeout' })
      .mockImplementationOnce(async (_input, options) => task(11, 'pending', { client_request_id: options.idempotencyKey }))
    mocks.getImageTask
      .mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      .mockRejectedValueOnce({ status: 429, message: 'slow down', retry_after_seconds: 3 })
      .mockResolvedValueOnce(task(11, 'running'))
      .mockResolvedValueOnce(task(11, 'succeeded', { images: [{ id: 1, url: '/img/1', output_format: 'png' }] }))
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(60_000)

    expect(mocks.createImageTask).toHaveBeenCalledTimes(2)
    const firstKey = mocks.createImageTask.mock.calls[0][1].idempotencyKey
    expect(firstKey).toMatch(/^img-/)
    expect(mocks.createImageTask.mock.calls[1][1].idempotencyKey).toBe(firstKey)
    expect(mocks.getImageTask).toHaveBeenCalledTimes(4)
    expect(generateFailedShown()).toBe(false)
    expect(mocks.showError).not.toHaveBeenCalled()
    expect(mocks.showSuccess).toHaveBeenCalledWith('imageCreator.generateSuccess')
    expect(pendingRecords(1)).toEqual([])
    wrapper.unmount()
  })

  it('shows pending confirmation instead of failure while the status is unavailable, and re-check resumes', async () => {
    mocks.createImageTask.mockResolvedValue(task(12, 'pending'))
    mocks.getImageTask.mockRejectedValue({ status: 503, message: 'unavailable' })
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(20_000)

    expect(wrapper.find('[data-testid="image-status-unknown"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('imageCreator.statusUnknownHint')
    expect(mocks.showError).not.toHaveBeenCalled()
    expect(wrapper.get('button.btn-primary').attributes('disabled')).toBeUndefined()

    mocks.getImageTask.mockReset()
    mocks.getImageTask.mockResolvedValue(task(12, 'succeeded', { images: [] }))
    await wrapper.get('[data-testid="image-status-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.getImageTask).toHaveBeenCalledWith(12, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(wrapper.find('[data-testid="image-status-unknown"]').exists()).toBe(false)
    expect(mocks.showSuccess).toHaveBeenCalled()
    expect(mocks.showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reports a server rejection as a failure without retrying', async () => {
    mocks.createImageTask.mockRejectedValue({ status: 429, reason: 'IMAGE_CREATOR_TASK_LIMIT_EXCEEDED', message: 'limit (2)' })
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(mocks.createImageTask).toHaveBeenCalledTimes(1)
    expect(mocks.showError).toHaveBeenCalledWith('limit (2)')
    expect(pendingRecords(1)).toEqual([])
    wrapper.unmount()
  })

  it('does not restart polling when a submit resolves after unmount, and the next mount recovers by key', async () => {
    const submit = deferred<ReturnType<typeof task>>()
    mocks.createImageTask.mockReturnValue(submit.promise)
    const wrapper = await mountView()
    await generate(wrapper)
    const key = mocks.createImageTask.mock.calls[0][1].idempotencyKey as string
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key, userId: 1, surface: 'creator' })])
    wrapper.unmount()

    submit.resolve(task(21, 'running', { client_request_id: key }))
    await vi.advanceTimersByTimeAsync(30_000)
    expect(mocks.getImageTask).not.toHaveBeenCalled()
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key, taskId: 21 })])

    mocks.listImageTasks.mockResolvedValue({ tasks: [task(21, 'running', { client_request_id: key })], images: [] })
    mocks.getImageTask.mockResolvedValue(task(21, 'succeeded', { client_request_id: key }))
    const remounted = await mountView()
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.getImageTask).toHaveBeenCalledWith(21, expect.anything())
    expect(mocks.showSuccess).toHaveBeenCalled()
    expect(pendingRecords(1)).toEqual([])
    remounted.unmount()
  })

  it('only recovers recovery records of the signed-in account', async () => {
    const key = 'img-33333333-3333-4333-8333-333333333333'
    localStorage.setItem(`${PENDING_PREFIX}1`, JSON.stringify([
      { key, userId: 1, surface: 'creator', createdAt: Date.now() - 10 * 60_000 },
    ]))
    mocks.auth.user = { id: 2 }
    const other = await mountView()
    expect(mocks.findImageTaskByRequestKey).not.toHaveBeenCalled()
    expect(other.find('[data-testid="image-status-unknown"]').exists()).toBe(false)
    other.unmount()
    expect(pendingRecords(1)).toHaveLength(1)

    mocks.auth.user = { id: 1 }
    mocks.findImageTaskByRequestKey.mockResolvedValue(null)
    const owner = await mountView()
    expect(mocks.findImageTaskByRequestKey).toHaveBeenCalledWith(key, expect.anything())
    // Not found is not proof that no task exists: the key stays and the state
    // stays unconfirmed.
    expect(owner.get('[data-testid="image-status-unknown-hint"]').text()).toBe('imageCreator.notFoundYetHint')
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key })])
    owner.unmount()
  })

  it('recovers a request the server committed after the old two-minute window', async () => {
    const key = 'img-55555555-5555-4555-8555-555555555555'
    localStorage.setItem(`${PENDING_PREFIX}1`, JSON.stringify([
      { key, userId: 1, surface: 'creator', createdAt: Date.now() - 30 * 60_000 },
    ]))
    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(null)
    const wrapper = await mountView()
    expect(wrapper.get('[data-testid="image-status-unknown-hint"]').text()).toBe('imageCreator.notFoundYetHint')
    expect(wrapper.find('[data-testid="image-status-dismiss"]').exists()).toBe(false)

    // The next lookup by the same key finds the late task.
    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(task(91, 'running', { client_request_id: key }))
    mocks.getImageTask.mockResolvedValue(task(91, 'succeeded', { client_request_id: key }))
    await wrapper.get('[data-testid="image-status-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.findImageTaskByRequestKey).toHaveBeenLastCalledWith(key, expect.anything())
    expect(mocks.getImageTask).toHaveBeenCalledWith(91, expect.anything())
    expect(mocks.showSuccess).toHaveBeenCalled()
    expect(wrapper.find('[data-testid="image-status-unknown"]').exists()).toBe(false)
    expect(pendingRecords(1)).toEqual([])
    expect(wrapper.text()).not.toContain('submitNotReceived')
    expect(mocks.showWarning.mock.calls.flat().join(' ')).not.toContain('submitNotReceived')
    wrapper.unmount()
  })

  it('says an expired recovery record cannot be confirmed automatically and keeps the key queryable', async () => {
    const key = 'img-66666666-6666-4666-8666-666666666666'
    localStorage.setItem(`${PENDING_PREFIX}1`, JSON.stringify([
      { key, userId: 1, surface: 'creator', createdAt: Date.now() - 25 * 60 * 60_000 },
    ]))
    const wrapper = await mountView()
    // No automatic conclusion is drawn from an expired record.
    expect(mocks.findImageTaskByRequestKey).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="image-status-unknown-hint"]').text()).toBe('imageCreator.recoveryExpiredHint')
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key, expiredAt: expect.any(Number) })])

    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(null)
    await wrapper.get('[data-testid="image-status-recheck"]').trigger('click')
    await flushPromises()
    expect(mocks.findImageTaskByRequestKey).toHaveBeenCalledWith(key, expect.anything())
    expect(wrapper.get('[data-testid="image-status-unknown-hint"]').text()).toBe('imageCreator.recoveryExpiredHint')
    expect(pendingRecords(1)).toHaveLength(1)

    // Only an explicit acknowledgement drops the expired record.
    await wrapper.get('[data-testid="image-status-dismiss"]').trigger('click')
    expect(wrapper.find('[data-testid="image-status-unknown"]').exists()).toBe(false)
    expect(pendingRecords(1)).toEqual([])
    expect(wrapper.text()).not.toContain('submitNotReceived')
    wrapper.unmount()
  })

  it('stops observing on unmount without canceling the server task', async () => {
    mocks.createImageTask.mockResolvedValue(task(31, 'pending'))
    const poll = deferred<ReturnType<typeof task>>()
    mocks.getImageTask.mockReturnValue(poll.promise)
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(0)
    const signal = mocks.getImageTask.mock.calls[0][1].signal as AbortSignal
    wrapper.unmount()
    expect(signal.aborted).toBe(true)
    poll.reject({ status: 0 })
    await vi.advanceTimersByTimeAsync(60_000)
    expect(mocks.getImageTask).toHaveBeenCalledTimes(1)
    expect(mocks.showError).not.toHaveBeenCalled()
    expect(mocks.showWarning).not.toHaveBeenCalled()
  })
})
