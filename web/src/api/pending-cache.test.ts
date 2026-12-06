import { afterEach, describe, expect, it, vi } from 'vitest'
import { getPendingResponse } from './pending-cache'

describe('pending response identity', () => {
  afterEach(() => vi.unstubAllGlobals())

  it.each([
    ['gw-1', 'matching', 'completed'],
    ['gw-1', 'different-turn', 'not_found'],
    ['gw-1', '', 'not_found'],
    ['different-session', 'matching', 'not_found'],
  ])('accepts only the requested session %s and request %s', async (session, request, status) => {
    const fetch = vi.fn(async () => new Response('data: {"choices":[{"delta":{"content":"cached"}}]}\n\n', {
      headers: {
        'Content-Type': 'text/event-stream',
        'X-Gw-Pending-Replay': 'true',
        'X-Gw-Pending-Session': session,
        'X-Gw-Pending-Request': request,
        'X-Gw-Routed-Model': 'winner-b',
      },
    }))
    vi.stubGlobal('fetch', fetch)

    const result = await getPendingResponse('gw-1', 'sk-test', 'matching')

    expect(fetch).toHaveBeenCalledWith('/v1/sessions/gw-1/pending-response?request_id=matching', expect.anything())
    expect(result.status).toBe(status)
    expect(result.routedModel).toBe(status === 'completed' ? 'winner-b' : undefined)
    expect(Boolean(result.body)).toBe(status === 'completed')
  })
})
