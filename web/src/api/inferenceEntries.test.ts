import { expect, it, vi } from 'vitest'
import { req } from './_core'
import { sessionPingCredential, testCredentialModel } from './credential-monitor'
import { probeModel } from './logs'
import { startCredentialCheck } from './providers'

vi.mock('./_core', () => ({ req: vi.fn() }))

it('keeps credential checks, queued probes, pinned inference and routing independent', async () => {
  const model = 'vendor/a'
  await startCredentialCheck(2, 41)
  await testCredentialModel(41, model)
  await sessionPingCredential(41, model)
  await probeModel('standard')
  expect(vi.mocked(req).mock.calls).toEqual([
    ['POST', '/api/providers/2/credentials/41/check'],
    ['POST', '/api/credentials/41/models/vendor%2Fa/test'],
    ['POST', '/api/admin/credentials/41/session-ping', { model }],
    ['POST', '/api/routing/probe', {
      model: 'standard', messages: [{ role: 'user', content: expect.any(String) }],
      max_tokens: 20, client_profile: 'roocode', request_mode: 'chat',
    }],
  ])
})
