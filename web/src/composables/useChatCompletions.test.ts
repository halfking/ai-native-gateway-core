import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import {
  buildChatCompletionBody,
  messagesForApi,
  type ChatCompletionOptions,
} from './useChatCompletions'

describe('buildChatCompletionBody', () => {
  const base: ChatCompletionOptions = {
    apiKey: 'sk-test',
    model: 'auto',
    messages: [{ role: 'user', content: 'hi' }],
    taskId: 'task-1',
    gwSessionId: 'sid-1',
  }

  it('defaults to stream true and max_tokens 2048', () => {
    const body = buildChatCompletionBody(base, 'sid-1')
    expect(body.stream).toBe(true)
    expect(body.max_tokens).toBe(2048)
    expect(body.model).toBe('auto')
  })

  it('sets stream false for chat mode', () => {
    const body = buildChatCompletionBody({ ...base, stream: false }, 'sid-1')
    expect(body.stream).toBe(false)
  })

  it('injects system prompt ahead of messages', () => {
    const body = buildChatCompletionBody(
      { ...base, systemPrompt: '  Be terse.  ' },
      'sid-1',
    )
    const msgs = body.messages as Array<{ role: string; content: string }>
    expect(msgs[0]).toEqual({ role: 'system', content: 'Be terse.' })
    expect(msgs[1]).toEqual({ role: 'user', content: 'hi' })
  })

  it('passes sampling params and omits empty stop', () => {
    const body = buildChatCompletionBody(
      {
        ...base,
        temperature: 0.2,
        topP: 0.9,
        presencePenalty: 0.1,
        frequencyPenalty: -0.5,
        stop: [],
      },
      null,
    )
    expect(body.temperature).toBe(0.2)
    expect(body.top_p).toBe(0.9)
    expect(body.presence_penalty).toBe(0.1)
    expect(body.frequency_penalty).toBe(-0.5)
    expect(body.stop).toBeUndefined()
  })

  it('serializes single stop as string and multi as array', () => {
    expect(
      buildChatCompletionBody({ ...base, stop: ['END'] }, null).stop,
    ).toBe('END')
    expect(
      buildChatCompletionBody({ ...base, stop: ['A', 'B'] }, null).stop,
    ).toEqual(['A', 'B'])
  })
})

describe('messagesForApi', () => {
  it('strips assistant error bubbles', () => {
    const out = messagesForApi([
      { role: 'user', content: 'q' },
      { role: 'assistant', content: '错误：boom' },
      { role: 'assistant', content: 'ok' },
    ])
    expect(out).toEqual([
      { role: 'user', content: 'q' },
      { role: 'assistant', content: 'ok' },
    ])
  })
})

describe('shouldTryCacheResume', () => {
  const retry = {
    apiKey: 'sk', model: 'auto', taskId: 't1', gwSessionId: 'gw-1',
    messages: [{ role: 'user' as const, content: 'q1' }],
  }

  it('does not query latest pending for a fresh or unidentified turn', async () => {
    const { shouldTryCacheResume } = await import('./useChatCompletions')
    expect(shouldTryCacheResume(retry)).toBe(false)
  })

  it('recovers an identified interrupted request', async () => {
    const { shouldTryCacheResume } = await import('./useChatCompletions')
    const resumeRequest = { sessionId: 'gw-1', requestId: 'interrupted-1' }
    expect(shouldTryCacheResume({ ...retry, resumeRequest })).toBe(true)
  })

  it.each(['session_title', 'session_summary'] as const)('skips cache for utility request %s', async (requestPurpose) => {
    const { shouldTryCacheResume } = await import('./useChatCompletions')
    const resumeRequest = { sessionId: 'gw-1', requestId: 'interrupted-1' }
    expect(shouldTryCacheResume({ ...retry, requestPurpose, resumeRequest })).toBe(false)
  })
})

describe('chatCompletion multi-turn must not replay prior pending cache', () => {
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    vi.resetModules()
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
    vi.restoreAllMocks()
  })

  it('issues a fresh upstream call on turn 2 even when pending cache has turn-1 body', async () => {
    const getPendingResponse = vi.fn(async () => ({
      status: 'completed' as const,
      body: 'data: {"choices":[{"delta":{"content":"OLD_TURN1"}}]}\n\n',
    }))
    vi.doMock('../api', () => ({
      createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
      getPendingResponse,
    }))

    globalThis.fetch = vi.fn(async () =>
      new Response(
        JSON.stringify({
          choices: [{ message: { content: 'NEW_TURN2' } }],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    ) as unknown as typeof fetch

    const { chatCompletion } = await import('./useChatCompletions')
    const result = await chatCompletion({
      apiKey: 'sk',
      model: 'auto',
      taskId: 't1',
      gwSessionId: 'gw-1',
      stream: false,
      messages: [
        { role: 'user', content: 'q1' },
        { role: 'assistant', content: 'a1' },
        { role: 'user', content: 'q2' },
      ],
    })

    expect(result.content).toBe('NEW_TURN2')
    expect(result.resumed).toBeUndefined()
    expect(getPendingResponse).not.toHaveBeenCalled()
    expect(globalThis.fetch).toHaveBeenCalled()
  })
})

describe('chatCompletion abort + non-stream', () => {
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    vi.resetModules()
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
    vi.restoreAllMocks()
  })

  it('sends stream:false and returns JSON content', async () => {
    globalThis.fetch = vi.fn(async () =>
      new Response(
        JSON.stringify({
          choices: [{ message: { content: 'hello-batch' } }],
          usage: { prompt_tokens: 1, completion_tokens: 2, total_tokens: 3 },
          model: 'provider/deployment-echo',
        }),
        {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
            'X-Gw-Auto-Decision': JSON.stringify({ chosen_model: 'plan-a' }),
            'X-Gw-Routed-Model': 'winner-b',
          },
        },
      ),
    ) as unknown as typeof fetch

    vi.doMock('../api', () => ({
      createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
      getPendingResponse: vi.fn(async () => ({ status: 'not_found' })),
    }))

    const { chatCompletion } = await import('./useChatCompletions')
    const result = await chatCompletion({
      apiKey: 'sk',
      model: 'auto',
      messages: [{ role: 'user', content: 'hi' }],
      taskId: 't1',
      gwSessionId: 'gw-1',
      stream: false,
      temperature: 0.5,
    })

    expect(result.content).toBe('hello-batch')
    expect(result.usage?.totalTokens).toBe(3)
    expect(result.resolvedModel).toBe('winner-b')
    const call = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0]
    const body = JSON.parse(call[1].body as string)
    expect(body.stream).toBe(false)
    expect(body.temperature).toBe(0.5)
  })

  it('leaves an Auto reply unlabelled when only the plan and provider echo are present', async () => {
    vi.doMock('../api', () => ({
      createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
      getPendingResponse: vi.fn(async () => ({ status: 'not_found' })),
    }))
    globalThis.fetch = vi.fn(async () => new Response(
      JSON.stringify({ model: 'provider/echo', choices: [{ message: { content: 'ok' } }] }),
      { headers: { 'Content-Type': 'application/json', 'X-Gw-Auto-Decision': '{"chosen_model":"plan-a"}' } },
    ))

    const { chatCompletion } = await import('./useChatCompletions')
    const result = await chatCompletion({
      apiKey: 'sk', model: 'auto', taskId: 't1', gwSessionId: 'gw-1', stream: false,
      messages: [{ role: 'user', content: 'hi' }],
    })

    expect(result.content).toBe('ok')
    expect(result.resolvedModel).toBeNull()
  })

  it.each([false, true])('uses the gateway completion marker when resumed=%s', async (resumed) => {
    const body = `: ping\n\ndata: {"model":"plan-a","choices":[{"delta":{"content":"ok"}}]}\n\n: gw-routed-model-preview: "winner-b"\n\ndata: [DONE]\n\n: gw-routed-model: "winner-b"\n\n`
    const pending = vi.fn(async () => ({ status: 'completed', body, routedModel: 'winner-b' }))
    vi.doMock('../api', () => ({
      createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
      getPendingResponse: pending,
    }))
    const upstream = vi.fn(async () => new Response(body, {
      headers: { 'Content-Type': 'text/event-stream', 'X-Gw-Auto-Decision': '{"chosen_model":"plan-a"}' },
    }))
    globalThis.fetch = upstream

    const { chatCompletion } = await import('./useChatCompletions')
    const result = await chatCompletion({
      apiKey: 'sk', model: 'auto', taskId: 't1', gwSessionId: 'gw-1',
      resumeRequest: resumed ? { sessionId: 'gw-1', requestId: 'interrupted-1' } : undefined,
      messages: [{ role: 'user', content: 'hi' }],
    })

    expect(result.content).toBe('ok')
    expect(result.resolvedModel).toBe('winner-b')
    expect(result.resumed ?? false).toBe(resumed)
    expect(upstream).toHaveBeenCalledTimes(resumed ? 0 : 1)
    if (resumed) expect(pending).toHaveBeenCalledExactlyOnceWith('gw-1', 'sk', 'interrupted-1')
  })

  it.each(['', 'data: [DONE]\n\n', 'data: {"error":{"message":"interrupted"}}\n\ndata: [DONE]\n\n'])(
    'keeps an interrupted stream model out of the completed result (%j)', async (terminal) => {
      const body = 'data: {"choices":[{"delta":{"content":"partial"}}]}\n\n: gw-routed-model-preview: "winner-b"\n\n' + terminal
      vi.doMock('../api', () => ({
        createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
        getPendingResponse: vi.fn(async () => ({ status: 'not_found' })),
      }))
      globalThis.fetch = vi.fn(async () => new Response(body, { headers: {
        'Content-Type': 'text/event-stream', 'X-Request-Id': 'interrupted-1', 'X-Gw-Session-Id-Resume': 'gw-rebound',
      } }))

      const { chatCompletion } = await import('./useChatCompletions')
      const onRoutedModel = vi.fn()
      const onStartedRequest = vi.fn()
      const result = await chatCompletion({
        apiKey: 'sk', model: 'auto', taskId: 't1', gwSessionId: 'gw-1', onRoutedModel, onStartedRequest,
        messages: [{ role: 'user', content: 'hi' }],
      })

      expect(result.content).toBe('partial')
      expect(onRoutedModel).toHaveBeenCalledExactlyOnceWith('winner-b')
      expect(result.resolvedModel).toBeNull()
      expect(result.interrupted).toBe(true)
      expect(onStartedRequest).toHaveBeenCalledExactlyOnceWith({ sessionId: 'gw-rebound', requestId: 'interrupted-1' })
    },
  )

  it('throws AbortError when signal already aborted', async () => {
    vi.doMock('../api', () => ({
      createGatewaySession: vi.fn(async () => ({ session_id: 'gw-1' })),
      getPendingResponse: vi.fn(async () => ({ status: 'not_found' })),
    }))
    const { chatCompletion, isAbortError } = await import('./useChatCompletions')
    const ctrl = new AbortController()
    ctrl.abort()
    await expect(
      chatCompletion({
        apiKey: 'sk',
        model: 'auto',
        messages: [{ role: 'user', content: 'hi' }],
        taskId: 't1',
        gwSessionId: 'gw-1',
        signal: ctrl.signal,
      }),
    ).rejects.toSatisfy((e: unknown) => isAbortError(e))
  })
})
