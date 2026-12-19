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
vi.mock('@/api', () => ({
  keysAPI: { list: mocks.listKeys },
  userChannelsAPI: { getAvailable: vi.fn().mockResolvedValue([]) },
}))
vi.mock('@/api/chatStudio', () => ({
  CHAT_STUDIO_DEFAULT_MODEL: 'gpt-5',
  createChatCompletionStream: vi.fn(),
  isAbortError: () => false,
  listChatModels: vi.fn().mockResolvedValue([]),
}))
vi.mock('@/api/promptMarket', () => ({
  PROMPT_MARKET_SOURCE_OPTIONS: [],
  createPromptFavorite: vi.fn(),
  deletePromptFavorite: vi.fn(),
  fetchPromptFavorites: vi.fn().mockResolvedValue([]),
  fetchPromptMarketPrompts: vi.fn().mockResolvedValue([]),
  promptFavoriteKey: () => '',
  promptFavoriteRecordKey: () => '',
  promptFavoriteToBananaPrompt: (value: unknown) => value,
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }) }))
vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError: mocks.showError, showWarning: mocks.showWarning, showSuccess: mocks.showSuccess, showInfo: mocks.showInfo }),
  useAuthStore: () => mocks.auth,
}))
vi.mock('@/utils/apiKeyCapabilities', () => ({
  apiKeyChatGroups: () => [],
  apiKeySupportsChat: () => true,
  apiKeySupportsOpenAIImageGeneration: () => true,
  primaryAPIKeyGroupName: () => 'image',
}))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/Select.vue', () => ({ default: { props: ['modelValue', 'options'], template: '<div />' } }))
vi.mock('@/components/icons/Icon.vue', () => ({ default: { template: '<i />' } }))

import ChatImageStudioView from '../ChatImageStudioView.vue'

const STUDIO_KEY = 'sub2api:chat-image-studio:v1'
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
  const wrapper = mount(ChatImageStudioView)
  await flushPromises()
  return wrapper
}

async function generate(wrapper: VueWrapper, text = 'a lighthouse at dawn'): Promise<void> {
  await wrapper.get('[data-testid="studio-message-input"]').setValue(text)
  await wrapper.get('[data-testid="studio-submit-button"]').trigger('click')
}

function assistantMessages(wrapper: VueWrapper) {
  return wrapper.findAll('[data-testid="studio-message-assistant"]')
}

function storedImageMessages(): Array<Record<string, any>> {
  const payload = JSON.parse(localStorage.getItem(STUDIO_KEY) || '{}')
  return (payload.sessions || []).flatMap((session: any) => session.messages).filter((message: any) => message.kind === 'image')
}

function pendingRecords(userId: number): Array<Record<string, unknown>> {
  return JSON.parse(localStorage.getItem(`${PENDING_PREFIX}${userId}`) || '[]')
}

describe('ChatImageStudioView image task state', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
    localStorage.clear()
    mocks.auth.user = { id: 1 }
    mocks.listKeys.mockResolvedValue({ items: [{ id: 7, name: 'k', key: 'sk-k', status: 'active' }] })
    mocks.listImageTasks.mockResolvedValue({ tasks: [], images: [] })
    mocks.downloadImageFile.mockResolvedValue(new Blob(['x']))
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() }))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('keeps polling through a single 5xx and a 429 and ends with the server result', async () => {
    mocks.createImageTask.mockImplementation(async (_input, options) => task(41, 'pending', { client_request_id: options.idempotencyKey }))
    mocks.getImageTask
      .mockRejectedValueOnce({ status: 500, message: 'internal' })
      .mockRejectedValueOnce({ status: 429, message: 'slow down', retry_after_seconds: 4 })
      .mockResolvedValueOnce(task(41, 'succeeded', { prompt: 'done prompt', images: [{ id: 5, url: '/img/5', output_format: 'png' }] }))
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(60_000)

    const message = assistantMessages(wrapper)[0]
    expect(message.text()).toContain('chatImageStudio.status.succeeded')
    expect(message.text()).not.toContain('chatImageStudio.status.failed')
    expect(mocks.showError).not.toHaveBeenCalled()
    expect(storedImageMessages()[0]).toMatchObject({ taskId: 41, status: 'succeeded' })
    expect(pendingRecords(1)).toEqual([])
    wrapper.unmount()
  })

  it('marks sustained unavailability as status unknown with a re-check, never as failed', async () => {
    mocks.createImageTask.mockResolvedValue(task(42, 'pending'))
    mocks.getImageTask.mockRejectedValue({ status: 503, message: 'unavailable' })
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(20_000)

    const message = assistantMessages(wrapper)[0]
    expect(message.text()).toContain('chatImageStudio.status.unknown')
    expect(message.text()).not.toContain('chatImageStudio.status.failed')
    expect(message.find('[data-testid="studio-image-recheck"]').exists()).toBe(true)
    expect(mocks.showError).not.toHaveBeenCalled()

    mocks.getImageTask.mockReset()
    mocks.getImageTask.mockResolvedValue(task(42, 'failed', { error_message: 'upstream refused' }))
    await message.get('[data-testid="studio-image-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    // The server's own terminal state is shown once it is reachable again.
    expect(assistantMessages(wrapper)[0].text()).toContain('upstream refused')
    expect(assistantMessages(wrapper)[0].text()).toContain('chatImageStudio.status.failed')
    wrapper.unmount()
  })

  it('does not let a late error of the previous task touch the new task', async () => {
    const lateOldPoll = deferred<ReturnType<typeof task>>()
    let oldPolls = 0
    mocks.createImageTask
      .mockResolvedValueOnce(task(51, 'pending'))
      .mockResolvedValueOnce(task(52, 'pending'))
    let newPolls = 0
    mocks.getImageTask.mockImplementation(async (id: number) => {
      if (id === 51) {
        oldPolls += 1
        if (oldPolls <= 3) throw { status: 503 }
        return lateOldPoll.promise
      }
      newPolls += 1
      return newPolls === 1 ? task(52, 'running') : task(52, 'succeeded', { prompt: 'second result' })
    })
    const wrapper = await mountView()
    await generate(wrapper, 'first')
    await vi.advanceTimersByTimeAsync(7_500)
    expect(assistantMessages(wrapper)[0].text()).toContain('chatImageStudio.status.unknown')
    await vi.advanceTimersByTimeAsync(10_000)
    expect(oldPolls).toBe(4)

    await generate(wrapper, 'second')
    await vi.advanceTimersByTimeAsync(0)
    lateOldPoll.reject({ status: 404, message: 'late old error' })
    await vi.advanceTimersByTimeAsync(0)

    const [first, second] = assistantMessages(wrapper)
    expect(second.text()).toContain('chatImageStudio.status.running')
    expect(second.text()).not.toContain('late old error')
    expect(first.text()).not.toContain('late old error')
    expect(storedImageMessages()[1]).toMatchObject({ taskId: 52, status: 'running' })
    // The late error neither stopped nor redirected the new task's polling.
    await vi.advanceTimersByTimeAsync(2500)
    expect(assistantMessages(wrapper)[1].text()).toContain('chatImageStudio.status.succeeded')
    expect(storedImageMessages()[1]).toMatchObject({ taskId: 52, status: 'succeeded', content: 'second result' })
    expect(mocks.showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps the submit association across unmount and recovers it by request key on the next mount', async () => {
    const submit = deferred<ReturnType<typeof task>>()
    mocks.createImageTask.mockReturnValue(submit.promise)
    const wrapper = await mountView()
    await generate(wrapper)
    const key = mocks.createImageTask.mock.calls[0][1].idempotencyKey as string
    // The key is persisted before the response arrives.
    expect(storedImageMessages()[0]).toMatchObject({ requestKey: key, status: 'pending' })
    wrapper.unmount()

    submit.resolve(task(61, 'running', { client_request_id: key }))
    await vi.advanceTimersByTimeAsync(30_000)
    expect(mocks.getImageTask).not.toHaveBeenCalled()
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key, taskId: 61, surface: 'studio' })])

    mocks.listImageTasks.mockResolvedValue({ tasks: [task(61, 'running', { client_request_id: key })], images: [] })
    mocks.getImageTask.mockResolvedValue(task(61, 'succeeded', { client_request_id: key, prompt: 'recovered' }))
    const remounted = await mountView()
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.getImageTask).toHaveBeenCalledWith(61, expect.anything())
    expect(assistantMessages(remounted)[0].text()).toContain('chatImageStudio.status.succeeded')
    expect(storedImageMessages()[0]).toMatchObject({ requestKey: key, taskId: 61, status: 'succeeded' })
    expect(pendingRecords(1)).toEqual([])
    remounted.unmount()
  })

  it('recovers a reloaded pending request by key only for the account that made it', async () => {
    const key = 'img-44444444-4444-4444-8444-444444444444'
    localStorage.setItem(STUDIO_KEY, JSON.stringify({
      currentSessionId: 's1',
      sessions: [{
        id: 's1', title: 't', createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
        messages: [
          { id: 'u1', role: 'user', kind: 'text', content: 'prompt', createdAt: new Date().toISOString() },
          { id: 'a1', role: 'assistant', kind: 'image', content: 'generating', createdAt: new Date().toISOString(), status: 'pending', requestKey: key },
        ],
      }],
    }))
    localStorage.setItem(`${PENDING_PREFIX}1`, JSON.stringify([
      { key, userId: 1, surface: 'studio', createdAt: Date.now(), sessionId: 's1', messageId: 'a1' },
    ]))

    mocks.auth.user = { id: 2 }
    const other = await mountView()
    expect(mocks.findImageTaskByRequestKey).not.toHaveBeenCalled()
    expect(storedImageMessages()[0]).toMatchObject({ status: 'pending' })
    expect(storedImageMessages()[0].taskId).toBeUndefined()
    other.unmount()
    expect(pendingRecords(1)).toHaveLength(1)

    mocks.auth.user = { id: 1 }
    mocks.findImageTaskByRequestKey.mockResolvedValue(task(71, 'succeeded', { client_request_id: key, prompt: 'from server' }))
    const owner = await mountView()
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.findImageTaskByRequestKey).toHaveBeenCalledWith(key, expect.anything())
    expect(storedImageMessages()[0]).toMatchObject({ taskId: 71, status: 'succeeded', content: 'from server' })
    expect(pendingRecords(1)).toEqual([])
    owner.unmount()
  })

  function seedPendingStudioRequest(key: string, recordCreatedAt: number): void {
    localStorage.setItem(STUDIO_KEY, JSON.stringify({
      currentSessionId: 's1',
      sessions: [{
        id: 's1', title: 't', createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
        messages: [
          { id: 'u1', role: 'user', kind: 'text', content: 'prompt', createdAt: new Date().toISOString() },
          { id: 'a1', role: 'assistant', kind: 'image', content: 'generating', createdAt: new Date().toISOString(), status: 'pending', requestKey: key },
        ],
      }],
    }))
    localStorage.setItem(`${PENDING_PREFIX}1`, JSON.stringify([
      { key, userId: 1, surface: 'studio', createdAt: recordCreatedAt, sessionId: 's1', messageId: 'a1' },
    ]))
  }

  it('keeps a request that is not found yet unconfirmed past the old two-minute window and attaches it once it appears', async () => {
    const key = 'img-77777777-7777-4777-8777-777777777777'
    seedPendingStudioRequest(key, Date.now() - 30 * 60_000)
    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(null)
    const wrapper = await mountView()

    const message = assistantMessages(wrapper)[0]
    expect(message.text()).toContain('chatImageStudio.status.unknown')
    expect(message.text()).toContain('chatImageStudio.notFoundYetHint')
    expect(message.text()).not.toContain('chatImageStudio.status.failed')
    expect(storedImageMessages()[0]).toMatchObject({ requestKey: key, status: 'unknown' })
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key })])

    // The task was committed late: the next lookup by the same key finds it.
    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(task(93, 'succeeded', { client_request_id: key, prompt: 'late result' }))
    await message.get('[data-testid="studio-image-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.findImageTaskByRequestKey).toHaveBeenLastCalledWith(key, expect.anything())
    expect(storedImageMessages()[0]).toMatchObject({ requestKey: key, taskId: 93, status: 'succeeded', content: 'late result' })
    expect(pendingRecords(1)).toEqual([])
    expect(wrapper.text()).not.toContain('submitNotReceived')
    expect(mocks.createImageTask).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('marks an expired recovery record as not confirmable without claiming the server has no task', async () => {
    const key = 'img-88888888-8888-4888-8888-888888888888'
    seedPendingStudioRequest(key, Date.now() - 25 * 60 * 60_000)
    const wrapper = await mountView()

    expect(mocks.findImageTaskByRequestKey).not.toHaveBeenCalled()
    const message = assistantMessages(wrapper)[0]
    expect(message.text()).toContain('chatImageStudio.recoveryExpiredHint')
    expect(message.text()).toContain('chatImageStudio.status.unknown')
    expect(storedImageMessages()[0]).toMatchObject({ requestKey: key, status: 'unknown' })

    // The key remains queryable by the user.
    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(null)
    await message.get('[data-testid="studio-image-recheck"]').trigger('click')
    await flushPromises()
    expect(mocks.findImageTaskByRequestKey).toHaveBeenCalledWith(key, expect.anything())
    expect(assistantMessages(wrapper)[0].text()).toContain('chatImageStudio.recoveryExpiredHint')
    expect(storedImageMessages()[0].requestKey).toBe(key)

    mocks.findImageTaskByRequestKey.mockResolvedValueOnce(task(94, 'running', { client_request_id: key }))
    mocks.getImageTask.mockResolvedValue(task(94, 'succeeded', { client_request_id: key, prompt: 'found later' }))
    await assistantMessages(wrapper)[0].get('[data-testid="studio-image-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(storedImageMessages()[0]).toMatchObject({ taskId: 94, status: 'succeeded', content: 'found later' })
    expect(wrapper.text()).not.toContain('submitNotReceived')
    wrapper.unmount()
  })

  it('re-submits an unconfirmed submission with the same key from the re-check button', async () => {
    mocks.createImageTask
      .mockRejectedValueOnce({ status: 0, code: 'ECONNABORTED' })
      .mockRejectedValueOnce({ status: 503 })
      .mockRejectedValueOnce({ status: 0, code: 'ERR_NETWORK' })
      .mockImplementationOnce(async (_input, options) => task(95, 'running', { client_request_id: options.idempotencyKey }))
    mocks.getImageTask.mockResolvedValue(task(95, 'running'))
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(30_000)
    const message = assistantMessages(wrapper)[0]
    expect(message.text()).toContain('chatImageStudio.submitUnknownHint')
    expect(message.text()).not.toContain('chatImageStudio.status.failed')
    const key = mocks.createImageTask.mock.calls[0][1].idempotencyKey
    expect(pendingRecords(1)).toEqual([expect.objectContaining({ key })])

    await message.get('[data-testid="studio-image-recheck"]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.createImageTask).toHaveBeenCalledTimes(4)
    expect(new Set(mocks.createImageTask.mock.calls.map((call) => call[1].idempotencyKey))).toEqual(new Set([key]))
    expect(storedImageMessages()[0]).toMatchObject({ taskId: 95, requestKey: key })
    wrapper.unmount()
  })

  it('retries a lost submit response with the same key instead of creating a second task', async () => {
    mocks.createImageTask
      .mockRejectedValueOnce({ status: 0, code: 'ECONNABORTED', message: 'timeout' })
      .mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      .mockImplementationOnce(async (_input, options) => task(81, 'running', { client_request_id: options.idempotencyKey }))
    mocks.getImageTask.mockResolvedValue(task(81, 'running'))
    const wrapper = await mountView()
    await generate(wrapper)
    await vi.advanceTimersByTimeAsync(10_000)
    const keys = mocks.createImageTask.mock.calls.map((call) => call[1].idempotencyKey)
    expect(keys).toHaveLength(3)
    expect(new Set(keys).size).toBe(1)
    expect(storedImageMessages()[0]).toMatchObject({ taskId: 81, requestKey: keys[0] })
    wrapper.unmount()
  })
})
