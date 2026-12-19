import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ImageCreatorTask } from '@/api/imageCreator'
import { createImageTaskPoller } from '../useImageTaskPoller'

function task(id: number, status: ImageCreatorTask['status']): ImageCreatorTask {
  return { id, status } as ImageCreatorTask
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function setup(fetchTask: (id: number, signal: AbortSignal) => Promise<ImageCreatorTask>) {
  const handlers = {
    onUpdate: vi.fn(),
    onTerminal: vi.fn(),
    onUnknown: vi.fn(),
    onRecovered: vi.fn(),
  }
  const poller = createImageTaskPoller<string>({
    fetchTask,
    intervalMs: 2500,
    maxDelayMs: 30_000,
    unknownAfterFailures: 3,
    maxFailureDurationMs: 10 * 60_000,
    ...handlers,
  })
  return { poller, ...handlers }
}

describe('createImageTaskPoller', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('recovers from a single 5xx without reporting a failure', async () => {
    const fetchTask = vi.fn()
      .mockResolvedValueOnce(task(1, 'running'))
      .mockRejectedValueOnce({ status: 502 })
      .mockResolvedValueOnce(task(1, 'succeeded'))
    const { poller, onTerminal, onUnknown } = setup(fetchTask)
    poller.start(1, 'msg-1')
    await vi.advanceTimersByTimeAsync(2500)
    await vi.advanceTimersByTimeAsync(2500)
    expect(onTerminal).toHaveBeenCalledWith(task(1, 'succeeded'), { taskId: 1, tag: 'msg-1' })
    expect(onUnknown).not.toHaveBeenCalled()
    expect(poller.isPolling()).toBe(false)
  })

  it('waits for Retry-After after a 429 and then continues', async () => {
    const fetchTask = vi.fn()
      .mockRejectedValueOnce({ status: 429, reason: 'RATE_LIMITED', retry_after_seconds: 12 })
      .mockResolvedValueOnce(task(1, 'failed'))
    const { poller, onTerminal, onUnknown } = setup(fetchTask)
    poller.start(1, 'msg-1')
    await vi.advanceTimersByTimeAsync(0)
    expect(fetchTask).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(11_000)
    expect(fetchTask).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(fetchTask).toHaveBeenCalledTimes(2)
    // The server's own failed state is final; the poll error was not.
    expect(onTerminal).toHaveBeenCalledWith(task(1, 'failed'), expect.anything())
    expect(onUnknown).not.toHaveBeenCalled()
  })

  it('reports unknown on sustained unavailability, keeps polling and trusts the server once it answers', async () => {
    const fetchTask = vi.fn().mockRejectedValue({ status: 503 })
    const { poller, onUnknown, onRecovered, onTerminal } = setup(fetchTask)
    poller.start(5, 'msg-5')
    await vi.advanceTimersByTimeAsync(0)
    await vi.advanceTimersByTimeAsync(2500)
    expect(onUnknown).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(5000)
    expect(onUnknown).toHaveBeenCalledTimes(1)
    expect(onUnknown).toHaveBeenCalledWith('unavailable', { status: 503 }, { taskId: 5, tag: 'msg-5' })
    expect(poller.isPolling(5)).toBe(true)

    fetchTask.mockResolvedValueOnce(task(5, 'running')).mockResolvedValueOnce(task(5, 'succeeded'))
    await vi.advanceTimersByTimeAsync(10_000)
    expect(onRecovered).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2500)
    expect(onTerminal).toHaveBeenCalledWith(task(5, 'succeeded'), expect.anything())
    expect(onUnknown).toHaveBeenCalledTimes(1)
  })

  it('stops after the maximum failure window and leaves the state unknown', async () => {
    const fetchTask = vi.fn().mockRejectedValue({ status: 0 })
    const { poller, onUnknown, onTerminal } = setup(fetchTask)
    poller.start(6, 'msg-6')
    await vi.advanceTimersByTimeAsync(11 * 60_000)
    expect(poller.isPolling()).toBe(false)
    const calls = fetchTask.mock.calls.length
    await vi.advanceTimersByTimeAsync(10 * 60_000)
    expect(fetchTask.mock.calls.length).toBe(calls)
    expect(onUnknown).toHaveBeenCalledTimes(1)
    expect(onTerminal).not.toHaveBeenCalled()
  })

  it('ignores a late error from the previous task after a new task started', async () => {
    const oldPoll = deferred<ImageCreatorTask>()
    const fetchTask = vi.fn((id: number) => (id === 1 ? oldPoll.promise : Promise.resolve(task(2, 'running'))))
    const { poller, onUnknown, onTerminal, onUpdate } = setup(fetchTask)
    poller.start(1, 'old-msg')
    poller.start(2, 'new-msg')
    await vi.advanceTimersByTimeAsync(0)
    oldPoll.reject({ status: 404 })
    await vi.advanceTimersByTimeAsync(0)
    expect(onUnknown).not.toHaveBeenCalled()
    expect(onTerminal).not.toHaveBeenCalled()
    expect(onUpdate).toHaveBeenCalledWith(task(2, 'running'), { taskId: 2, tag: 'new-msg' })
    expect(poller.isPolling(2)).toBe(true)
    // The in-flight request of the replaced task was aborted.
    expect((fetchTask.mock.calls[0] as unknown as [number, AbortSignal])[1].aborted).toBe(true)
  })

  it('does nothing after dispose, including for an in-flight response', async () => {
    const inFlight = deferred<ImageCreatorTask>()
    const fetchTask = vi.fn(() => inFlight.promise)
    const { poller, onTerminal, onUpdate } = setup(fetchTask)
    poller.start(3, 'msg-3')
    poller.dispose()
    inFlight.resolve(task(3, 'succeeded'))
    await vi.advanceTimersByTimeAsync(60_000)
    poller.start(4, 'msg-4')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fetchTask).toHaveBeenCalledTimes(1)
    expect(onTerminal).not.toHaveBeenCalled()
    expect(onUpdate).not.toHaveBeenCalled()
  })

  it('reports a task that is no longer visible as unknown, not failed', async () => {
    const fetchTask = vi.fn().mockRejectedValue({ status: 404 })
    const { poller, onUnknown, onTerminal } = setup(fetchTask)
    poller.start(8, 'msg-8')
    await vi.advanceTimersByTimeAsync(30_000)
    expect(fetchTask).toHaveBeenCalledTimes(1)
    expect(onUnknown).toHaveBeenCalledWith('not_found', { status: 404 }, { taskId: 8, tag: 'msg-8' })
    expect(onTerminal).not.toHaveBeenCalled()
  })
})
