import { createGatewaySession, getPendingResponse } from '../api'
import { surfaceError } from '../i18n/errorSurface'
import { usePersistedValue } from './usePersistedValue'

export interface ChatCompletionMessage {
  role: 'user' | 'assistant' | 'system'
  content: string
}

export interface TokenUsage {
  promptTokens: number
  completionTokens: number
  totalTokens: number
}

export interface GatewayRequestIdentity {
  sessionId: string
  requestId: string
}

export interface ChatCompletionOptions {
  requestPurpose?: 'session_title' | 'session_summary'
  apiKey: string
  model: string
  messages: ChatCompletionMessage[]
  taskId: string
  gwSessionId: string | null
  /** Default true (streaming). Set false for non-streaming Chat mode. */
  stream?: boolean
  maxTokens?: number
  temperature?: number
  topP?: number
  presencePenalty?: number
  frequencyPenalty?: number
  stop?: string[]
  /** Injected as a leading system message for the API call only (not persisted in UI bubbles). */
  systemPrompt?: string
  signal?: AbortSignal
  onDelta?: (text: string) => void
  onRoutedModel?: (model: string) => void
  onStartedRequest?: (request: GatewayRequestIdentity) => void
  /** Identity from response headers for the same interrupted user turn. */
  resumeRequest?: GatewayRequestIdentity
  /** Internal: one-shot retry after SESSION_FORBIDDEN */
  _sessionRetry?: boolean
}

/** Build OpenAI chat/completions JSON body from options (exported for tests). */
export function buildChatCompletionBody(opts: ChatCompletionOptions, gwSessionId: string | null) {
  const stream = opts.stream !== false
  const maxTokens = opts.maxTokens ?? 2048
  let messages = messagesForApi(opts.messages).map(({ role, content }) => ({ role, content }))
  const sys = opts.systemPrompt?.trim()
  if (sys) {
    messages = [{ role: 'system', content: sys }, ...messages]
  }
  const body: Record<string, unknown> = {
    model: opts.model,
    messages,
    max_tokens: maxTokens,
    stream,
    metadata: {
      task_id: opts.taskId,
      session_id: gwSessionId ?? opts.taskId,
    },
  }
  if (opts.temperature != null) body.temperature = opts.temperature
  if (opts.topP != null) body.top_p = opts.topP
  if (opts.presencePenalty != null) body.presence_penalty = opts.presencePenalty
  if (opts.frequencyPenalty != null) body.frequency_penalty = opts.frequencyPenalty
  if (opts.stop && opts.stop.length > 0) {
    body.stop = opts.stop.length === 1 ? opts.stop[0] : opts.stop
  }
  return body
}

export class AbortError extends Error {
  readonly code = 'ABORTED'
  constructor(message = 'aborted') {
    super(message)
    this.name = 'AbortError'
  }
}

export function isAbortError(e: unknown): boolean {
  if (e instanceof AbortError) return true
  if (e instanceof DOMException && e.name === 'AbortError') return true
  if (e instanceof Error && e.name === 'AbortError') return true
  return false
}

export interface ChatCompletionResult {
  content: string
  gwSessionId: string | null
  usage: TokenUsage | null
  /** Canonical model reported by the gateway for Auto, or the explicit selection. */
  resolvedModel: string | null
  interrupted?: boolean
  /**
   * Track C client-side resume: true when this response was reconstructed
   * from the gateway pending-response cache (no upstream call). Lets the
   * UI show a "已从缓存恢复" badge.
   */
  resumed?: boolean
}

export class SessionForbiddenError extends Error {
  readonly code = 'SESSION_FORBIDDEN'

  constructor(message: string) {
    super(message)
    this.name = 'SessionForbiddenError'
  }
}

export function isSessionForbiddenError(e: unknown): boolean {
  if (e instanceof SessionForbiddenError) return true
  const msg = surfaceError(e)
  return msg.includes('session not owned') || msg.includes('SESSION_FORBIDDEN')
}

export function emptyTokenUsage(): TokenUsage {
  return { promptTokens: 0, completionTokens: 0, totalTokens: 0 }
}

export function addTokenUsage(a: TokenUsage, b: TokenUsage | null | undefined): TokenUsage {
  if (!b) return { ...a }
  return {
    promptTokens: a.promptTokens + b.promptTokens,
    completionTokens: a.completionTokens + b.completionTokens,
    totalTokens: a.totalTokens + b.totalTokens,
  }
}

export function formatTokenCount(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 10_000) return `${(n / 1_000).toFixed(1)}k`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

function parseForbiddenFromResponse(status: number, raw: string): SessionForbiddenError | null {
  if (status !== 403) return null
  let msg = raw || `HTTP ${status}`
  let code: string | undefined
  try {
    const j = JSON.parse(raw)
    code = j?.error?.code as string | undefined
    const inner = j?.error?.message || j?.error || raw
    msg = typeof inner === 'string' ? inner : JSON.stringify(inner)
  } catch {
    msg = raw || msg
  }
  if (code === 'SESSION_FORBIDDEN' || msg.includes('session not owned')) {
    return new SessionForbiddenError(msg)
  }
  return null
}

const DEVICE_SEED_KEY = 'llmgw_device_seed'

// LP8 (2026-08-24): persist the per-device UUID through usePersistedValue so
// the seed write shares the lifecycle-flush / debounce / error-degrade
// primitives with useChatSessions / liveStreamPreferences. Seed is written
// once on first use; subsequent reads return the stored value without IO.
const deviceSeedPersisted = usePersistedValue<string>(
  DEVICE_SEED_KEY,
  () => crypto.randomUUID(),
  { immediate: true },
)

function deviceSeed(): string {
  return deviceSeedPersisted.value.value
}

/** Skip assistant error bubbles so retries are not polluted. */
export function messagesForApi(messages: ChatCompletionMessage[]): ChatCompletionMessage[] {
  return messages.filter(
    (m) => !(m.role === 'assistant' && m.content.startsWith('错误：')),
  )
}

async function ensureGwSession(apiKey: string, taskId: string, existing: string | null): Promise<string | null> {
  if (existing) return existing
  try {
    const created = await createGatewaySession(apiKey, taskId)
    return created.session_id
  } catch {
    return null
  }
}

function buildHeaders(opts: ChatCompletionOptions, gwSessionId: string | null): Record<string, string> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Authorization: `Bearer ${opts.apiKey}`,
    'X-Gw-Task-Id': opts.taskId,
    'X-Device-Seed': deviceSeed(),
  }
  if (gwSessionId) {
    headers['X-Gw-Session-Id'] = gwSessionId
  }
  headers['X-Gw-Request-Purpose'] = opts.requestPurpose ?? 'chat_reply'
  return headers
}

function numField(obj: Record<string, unknown>, ...keys: string[]): number {
  for (const k of keys) {
    const v = obj[k]
    if (typeof v === 'number' && Number.isFinite(v)) return v
  }
  return 0
}

export function parseUsageFromObject(obj: unknown): TokenUsage | null {
  if (!obj || typeof obj !== 'object') return null
  const usage = (obj as Record<string, unknown>).usage ?? obj
  if (!usage || typeof usage !== 'object') return null
  const u = usage as Record<string, unknown>
  const promptTokens = numField(u, 'prompt_tokens', 'input_tokens')
  const completionTokens = numField(u, 'completion_tokens', 'output_tokens')
  let totalTokens = numField(u, 'total_tokens')
  if (totalTokens === 0 && (promptTokens > 0 || completionTokens > 0)) {
    totalTokens = promptTokens + completionTokens
  }
  if (promptTokens === 0 && completionTokens === 0 && totalTokens === 0) return null
  return { promptTokens, completionTokens, totalTokens }
}

const ROUTED_MODEL_COMMENT = ': gw-routed-model: '
const ROUTED_MODEL_PREVIEW = ': gw-routed-model-preview: '

function parseRoutedModel(value: unknown): string | null {
  if (typeof value !== 'string') return null
  const model = value.trim()
  return model && model !== 'auto' && !model.startsWith('auto/') ? model : null
}

function parseRoutedModelComment(line: string, prefix: string): string | null {
  if (!line.startsWith(prefix)) return null
  try {
    return parseRoutedModel(JSON.parse(line.slice(prefix.length)))
  } catch {
    return null
  }
}

function parseSsePayload(line: string): {
  delta: string
  usage: TokenUsage | null
  routedModel?: string | null
  previewModel?: string | null
  done?: boolean
  failed?: boolean
} {
  const trimmed = line.trim()
  const empty = { delta: '', usage: null }
  if (!trimmed.startsWith('data:')) {
    return {
      ...empty,
      routedModel: parseRoutedModelComment(trimmed, ROUTED_MODEL_COMMENT),
      previewModel: parseRoutedModelComment(trimmed, ROUTED_MODEL_PREVIEW),
    }
  }
  const payload = trimmed.slice(5).trim()
  if (!payload) return empty
  if (payload === '[DONE]') return { ...empty, done: true }
  try {
    const obj = JSON.parse(payload) as Record<string, unknown>
    const delta =
      (obj?.choices as Array<{ delta?: { content?: string } }> | undefined)?.[0]?.delta?.content ?? ''
    const usage = parseUsageFromObject(obj)
    return { delta: delta || '', usage, failed: Boolean(obj?.error) }
  } catch {
    return empty
  }
}

function resolveModelName(
  requestedModel: string,
  routedModel: string | null,
): string | null {
  return requestedModel === 'auto' ? routedModel : requestedModel || null
}

/**
 * POST /v1/chat/completions with gateway session/task headers.
 * Uses streaming to avoid proxy/browser timeouts on model=auto (classifier + upstream).
 *
 * A retry of an identified interrupted request can replay that exact
 * response when the gateway has completed it.
 */
export async function chatCompletion(opts: ChatCompletionOptions): Promise<ChatCompletionResult> {
  if (opts.signal?.aborted) throw new AbortError()
  const resume = opts.resumeRequest
  if (resume && shouldTryCacheResume(opts)) {
    const cached = await getPendingResponse(resume.sessionId, opts.apiKey, resume.requestId)
    if (opts.signal?.aborted) throw new AbortError()
    if (cached.status === 'completed' && cached.body) {
      const resumed = replayCachedSseToResult(cached.body, opts.onDelta)
      if (resumed.content) {
        return {
          content: resumed.content,
          gwSessionId: resume.sessionId,
          usage: resumed.usage,
          resolvedModel: parseRoutedModel(cached.routedModel),
          resumed: true,
        }
      }
    }
  }

  if (opts.signal?.aborted) throw new AbortError()

  let gwSessionId = await ensureGwSession(opts.apiKey, opts.taskId, opts.gwSessionId)

  const body = buildChatCompletionBody(opts, gwSessionId)
  const wantStream = opts.stream !== false

  let resp: Response
  try {
    resp = await fetch('/v1/chat/completions', {
      method: 'POST',
      headers: buildHeaders(opts, gwSessionId),
      body: JSON.stringify(body),
      signal: opts.signal,
    })
  } catch (e) {
    if (isAbortError(e) || opts.signal?.aborted) throw new AbortError()
    throw e
  }

  const resumeHdr = resp.headers.get('X-Gw-Session-Id-Resume')
  gwSessionId = resumeHdr || gwSessionId || resp.headers.get('X-Gw-Session-Id')

  if (!resp.ok) {
    const raw = await resp.text()
    const forbidden = parseForbiddenFromResponse(resp.status, raw)
    if (forbidden && !opts._sessionRetry) {
      return chatCompletion({ ...opts, gwSessionId: null, resumeRequest: undefined, _sessionRetry: true })
    }
    if (forbidden) {
      throw forbidden
    }
    let msg = `HTTP ${resp.status}`
    try {
      const j = JSON.parse(raw)
      const inner = j?.error?.message || j?.error || raw
      msg = typeof inner === 'string' ? inner : JSON.stringify(inner)
    } catch {
      msg = raw || msg
    }
    throw new Error(msg)
  }

  const ct = resp.headers.get('Content-Type') ?? ''
  if (!wantStream || !ct.includes('text/event-stream') || !resp.body) {
    const raw = await resp.text()
    try {
      const data = JSON.parse(raw)
      const content = data?.choices?.[0]?.message?.content ?? ''
      const usage = parseUsageFromObject(data)
      return {
        content: content || raw.slice(0, 2000) || '（空响应）',
        gwSessionId,
        usage,
        resolvedModel: resolveModelName(opts.model, parseRoutedModel(resp.headers.get('X-Gw-Routed-Model'))),
      }
    } catch {
      return {
        content: raw.slice(0, 2000) || '（空响应）',
        gwSessionId,
        usage: null,
        resolvedModel: resolveModelName(opts.model, null),
      }
    }
  }

  const requestId = resp.headers.get('X-Request-Id')?.trim()
  if (requestId && gwSessionId && !opts.requestPurpose) {
    opts.onStartedRequest?.({ sessionId: gwSessionId, requestId })
  }
  const reader = resp.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let content = ''
  let latestUsage: TokenUsage | null = null
  let routedModel: string | null = null
  let announcedModel: string | null = null
  let streamFailed = false
  let streamDone = false

  const receiveLine = (line: string) => {
    const { delta, usage, routedModel: model, previewModel, failed, done } = parseSsePayload(line)
    if (failed) streamFailed = true
    if (done) streamDone = true
    if (model) routedModel = model
    const displayModel = model || previewModel
    if (displayModel && displayModel !== announcedModel && opts.model === 'auto' && !streamFailed) {
      announcedModel = displayModel
      opts.onRoutedModel?.(displayModel)
    }
    if (usage) latestUsage = usage
    if (delta) {
      content += delta
      opts.onDelta?.(delta)
    }
  }

  const onAbort = () => {
    void reader.cancel().catch(() => {})
  }
  opts.signal?.addEventListener('abort', onAbort, { once: true })

  try {
    while (true) {
      if (opts.signal?.aborted) throw new AbortError()
      const { done, value } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() ?? ''
      for (const line of lines) receiveLine(line)
    }

    if (buffer.trim()) receiveLine(buffer)
  } catch (e) {
    if (isAbortError(e) || opts.signal?.aborted) {
      if (content) {
        return {
          content,
          gwSessionId,
          usage: latestUsage,
          resolvedModel: resolveModelName(opts.model, null),
          interrupted: true,
        }
      }
      throw new AbortError()
    }
    throw e
  } finally {
    opts.signal?.removeEventListener('abort', onAbort)
  }

  const interrupted = !streamDone || streamFailed || Boolean(opts.signal?.aborted) || Boolean(announcedModel && !routedModel)
  return {
    content: content || '（空响应）',
    gwSessionId,
    usage: latestUsage,
    resolvedModel: resolveModelName(opts.model, interrupted ? null : routedModel),
    interrupted,
  }
}

// ── Cache resume helpers (Track C, 2026-06-21) ───────────────────────
// These functions reconstruct a ChatCompletionResult-shaped object from
// the cached SSE body returned by GET /v1/sessions/{sid}/pending-response.
// They reuse parseSsePayload so the replayed deltas match what the live
// stream would have produced.

export function shouldTryCacheResume(opts: ChatCompletionOptions): boolean {
  return !opts.requestPurpose && opts.stream !== false && opts.messages.at(-1)?.role === 'user' &&
    Boolean(opts.resumeRequest?.sessionId && opts.resumeRequest?.requestId)
}

/**
 * Replay a cached SSE body. Calls onDelta for each parsed delta so the
 * UI bubbles update in real time, just like a live stream. Returns the
 * accumulated content and last reported usage from the body.
 *
 * Tolerates malformed lines by skipping them (parseSsePayload swallows
 * JSON errors and returns an empty delta). Skips `[DONE]` sentinels.
 */
export function replayCachedSseToResult(
  sseBody: string,
  onDelta?: (text: string) => void,
): { content: string; usage: TokenUsage | null } {
  let content = ''
  let usage: TokenUsage | null = null
  for (const rawLine of sseBody.split('\n')) {
    const { delta, usage: lineUsage } = parseSsePayload(rawLine)
    if (lineUsage) usage = lineUsage
    if (delta) {
      content += delta
      onDelta?.(delta)
    }
  }
  return { content, usage }
}
