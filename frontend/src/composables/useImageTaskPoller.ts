/**
 * Polls one image creator task until the server reports a terminal state.
 *
 * - A single failed poll (network error, 429, 5xx) is never treated as a task
 *   failure: polling backs off (honoring Retry-After) and keeps going.
 * - After `unknownAfterFailures` consecutive transient failures the caller is
 *   told the state is unknown; polling continues in the background and
 *   `onRecovered` fires when the server answers again. After
 *   `maxFailureDurationMs` of continuous failures polling stops and the caller
 *   offers a manual re-check.
 * - Every poll carries a generation: a late response or error from a previous
 *   task, or one arriving after stop()/dispose(), is dropped.
 * - stop()/dispose() only stop observing; they never cancel the server task.
 */
import type { ImageCreatorTask } from '@/api/imageCreator'
import {
  classifyImageTaskError,
  imageTaskBackoffDelayMs,
  isTerminalImageTaskStatus,
  retryAfterMsFromError,
} from '@/utils/imageTaskRequest'

export type ImageTaskUnknownReason = 'unavailable' | 'not_found' | 'auth' | 'rejected'

export interface ImageTaskPollContext<TTag = unknown> {
  taskId: number
  tag: TTag
}

export interface ImageTaskPollerOptions<TTag = unknown> {
  fetchTask: (taskId: number, signal: AbortSignal) => Promise<ImageCreatorTask>
  onUpdate?: (task: ImageCreatorTask, context: ImageTaskPollContext<TTag>) => void
  onTerminal: (task: ImageCreatorTask, context: ImageTaskPollContext<TTag>) => void
  /** The task state cannot currently be confirmed. Not a server failure. */
  onUnknown: (reason: ImageTaskUnknownReason, error: unknown, context: ImageTaskPollContext<TTag>) => void
  /** A poll succeeded again after onUnknown('unavailable') and the task is still active. */
  onRecovered?: (task: ImageCreatorTask, context: ImageTaskPollContext<TTag>) => void
  intervalMs?: number
  maxDelayMs?: number
  unknownAfterFailures?: number
  maxFailureDurationMs?: number
  now?: () => number
}

export interface ImageTaskPoller<TTag = unknown> {
  start: (taskId: number, tag: TTag) => void
  stop: () => void
  dispose: () => void
  isPolling: (taskId?: number) => boolean
  readonly disposed: boolean
}

interface PollState<TTag> {
  taskId: number
  tag: TTag
  generation: number
  failures: number
  firstFailureAt: number | null
  unknownReported: boolean
}

export function createImageTaskPoller<TTag = unknown>(options: ImageTaskPollerOptions<TTag>): ImageTaskPoller<TTag> {
  const intervalMs = options.intervalMs ?? 2500
  const maxDelayMs = options.maxDelayMs ?? 30_000
  const unknownAfterFailures = Math.max(1, options.unknownAfterFailures ?? 3)
  const maxFailureDurationMs = options.maxFailureDurationMs ?? 10 * 60_000
  const now = options.now ?? (() => Date.now())

  let generation = 0
  let disposed = false
  let current: PollState<TTag> | null = null
  let timer: ReturnType<typeof setTimeout> | null = null
  let controller: AbortController | null = null

  function clearTimer(): void {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
  }

  function schedule(state: PollState<TTag>, delayMs: number): void {
    clearTimer()
    timer = setTimeout(() => {
      timer = null
      void tick(state)
    }, delayMs)
  }

  function isCurrent(state: PollState<TTag>): boolean {
    return !disposed && current === state && state.generation === generation
  }

  async function tick(state: PollState<TTag>): Promise<void> {
    if (!isCurrent(state)) return
    const requestController = new AbortController()
    controller = requestController
    const context: ImageTaskPollContext<TTag> = { taskId: state.taskId, tag: state.tag }
    try {
      const task = await options.fetchTask(state.taskId, requestController.signal)
      if (!isCurrent(state)) return
      const wasUnknown = state.unknownReported
      state.failures = 0
      state.firstFailureAt = null
      state.unknownReported = false
      if (isTerminalImageTaskStatus(task.status)) {
        current = null
        options.onTerminal(task, context)
        return
      }
      if (wasUnknown) options.onRecovered?.(task, context)
      options.onUpdate?.(task, context)
      if (isCurrent(state)) schedule(state, intervalMs)
    } catch (error) {
      // A late error from an older task or after stop() must not touch the
      // current task's state.
      if (!isCurrent(state)) return
      const kind = classifyImageTaskError(error, 'poll')
      if (kind === 'canceled') return
      if (kind === 'not_found' || kind === 'auth' || kind === 'definitive') {
        current = null
        options.onUnknown(kind === 'definitive' ? 'rejected' : kind, error, context)
        return
      }
      state.failures += 1
      const at = now()
      if (state.firstFailureAt === null) state.firstFailureAt = at
      if (!state.unknownReported && state.failures >= unknownAfterFailures) {
        state.unknownReported = true
        options.onUnknown('unavailable', error, context)
        if (!isCurrent(state)) return
      }
      if (at - state.firstFailureAt >= maxFailureDurationMs) {
        current = null
        if (!state.unknownReported) options.onUnknown('unavailable', error, context)
        return
      }
      schedule(state, imageTaskBackoffDelayMs(state.failures, intervalMs, maxDelayMs, retryAfterMsFromError(error)))
    } finally {
      if (controller === requestController) controller = null
    }
  }

  function stop(): void {
    generation += 1
    current = null
    clearTimer()
    controller?.abort()
    controller = null
  }

  return {
    start(taskId: number, tag: TTag): void {
      if (disposed) return
      stop()
      const state: PollState<TTag> = { taskId, tag, generation, failures: 0, firstFailureAt: null, unknownReported: false }
      current = state
      void tick(state)
    },
    stop,
    dispose(): void {
      disposed = true
      stop()
    },
    isPolling(taskId?: number): boolean {
      return current !== null && (taskId === undefined || current.taskId === taskId)
    },
    get disposed(): boolean {
      return disposed
    },
  }
}
