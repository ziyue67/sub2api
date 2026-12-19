import { beforeEach, describe, expect, it, vi } from 'vitest'

const client = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('../client', () => ({ apiClient: client }))

import { IMAGE_CREATOR_CREATE_TIMEOUT_MS, createImageTask, findImageTaskByRequestKey, getImageTask } from '../imageCreator'

const input = {
  apiKeyId: 7,
  model: 'gpt-image-2',
  prompt: 'a lighthouse',
  size: 'auto',
  quality: 'auto',
  count: 1,
  outputFormat: 'webp' as const,
  background: 'auto',
}

describe('image creator API idempotency contract', () => {
  beforeEach(() => vi.resetAllMocks())

  it('sends the request key as Idempotency-Key with the long submit timeout', async () => {
    client.post.mockResolvedValue({ data: { id: 1 } })
    const signal = new AbortController().signal
    await createImageTask(input, { idempotencyKey: 'img-key-0001', signal })
    expect(client.post).toHaveBeenCalledWith('/user/image-creator/tasks', expect.objectContaining({ prompt: 'a lighthouse' }), {
      timeout: IMAGE_CREATOR_CREATE_TIMEOUT_MS,
      signal,
      headers: { 'Idempotency-Key': 'img-key-0001' },
    })
  })

  it('keeps unkeyed submissions free of the header', async () => {
    client.post.mockResolvedValue({ data: { id: 1 } })
    await createImageTask(input)
    expect(client.post.mock.calls[0][2].headers).toBeUndefined()
  })

  it('resolves a request key through the owner-scoped task query', async () => {
    client.get.mockResolvedValueOnce({ data: { tasks: [{ id: 9, client_request_id: 'img-key-0002' }], images: [] } })
    await expect(findImageTaskByRequestKey('img-key-0002')).resolves.toMatchObject({ id: 9 })
    expect(client.get).toHaveBeenCalledWith('/user/image-creator/tasks', {
      params: { client_request_id: 'img-key-0002' },
      signal: undefined,
    })
    client.get.mockResolvedValueOnce({ data: { tasks: [], images: [] } })
    await expect(findImageTaskByRequestKey('img-key-0003')).resolves.toBeNull()
  })

  it('passes the abort signal to task polling', async () => {
    client.get.mockResolvedValue({ data: { id: 3 } })
    const signal = new AbortController().signal
    await getImageTask(3, { signal })
    expect(client.get).toHaveBeenCalledWith('/user/image-creator/tasks/3', { signal })
  })
})
