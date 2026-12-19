import { describe, expect, it } from 'vitest'
import enStudio from '../locales/en/chatImageStudio'
import zhStudio from '../locales/zh/chatImageStudio'
import enCreator from '../locales/en/imageCreator'
import zhCreator from '../locales/zh/imageCreator'

function strings(value: unknown): string[] {
  if (typeof value === 'string') return [value]
  if (value && typeof value === 'object') return Object.values(value).flatMap(strings)
  return []
}

// A missing lookup result or an expired local record is never proof that the
// server has no task, so no image task copy may claim it.
describe('image task unknown-state copy', () => {
  it.each([
    ['zh studio', zhStudio, ['没有创建任务', '未收到该请求', '未收到上一次请求']],
    ['zh creator', zhCreator, ['没有创建任务', '未收到该请求', '未收到上一次请求']],
    ['en studio', enStudio, ['no task was created', 'did not receive']],
    ['en creator', enCreator, ['no task was created', 'did not receive']],
  ])('%s never states the server did not receive the request', (_name, messages, phrases) => {
    const all = strings(messages).join('\n').toLowerCase()
    for (const phrase of phrases) expect(all).not.toContain(phrase.toLowerCase())
  })
})
