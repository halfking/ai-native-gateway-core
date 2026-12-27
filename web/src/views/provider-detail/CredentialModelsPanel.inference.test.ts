// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import CredentialModelsPanel from './CredentialModelsPanel.vue'

const getModels = vi.hoisted(() => vi.fn())
vi.mock('../../api/providers', () => ({ getCredentialModels: getModels }))

const binding = {
  id: 11, credential_id: 7, canonical_name: 'Alpha', standardized_name: 'Legacy',
  raw_model_name: 'vendor/a', outbound_model_name: 'endpoint', available: true,
}

function render(canManage = true) {
  return mount(CredentialModelsPanel, {
    props: { providerId: 3, credentialId: 7, canManage },
    global: {
      plugins: [createI18n({ legacy: false, missingWarn: false, fallbackWarn: false })],
      stubs: {
        ModelIdentityChip: true, ModelOfferDetailDrawer: true,
        InferenceTest: { name: 'InferenceTest', props: ['credentialId', 'model', 'canEdit'], template: '<div />' },
      },
    },
  })
}

describe('credential inference selection', () => {
  it('selects a bound standard name and sends only the corresponding raw name', async () => {
    getModels.mockResolvedValueOnce([
      binding,
      { ...binding, id: 12, canonical_name: '', standardized_name: 'Beta', raw_model_name: 'vendor/b' },
      { ...binding, id: 13, canonical_name: '', standardized_name: null, raw_model_name: 'unbound' },
    ])
    const panel = render()
    await flushPromises()
    expect(getModels).toHaveBeenCalledWith(3, 7)
    const select = panel.get('select.inference-model')
    expect(select.findAll('option').slice(1).map(o => o.text())).toEqual(['Alpha (vendor/a)', 'Beta (vendor/b)'])
    const control = () => panel.getComponent({ name: 'InferenceTest' }).props()
    expect(control().model).toBe('')
    await select.setValue('vendor/b')
    expect(control()).toEqual({ credentialId: 7, model: 'vendor/b', canEdit: true })
    await select.setValue('vendor/a')
    expect(control().model).toBe('vendor/a')
    expect(getModels).toHaveBeenCalledTimes(1)
  })

  it('keeps inference read-only for non-managers', async () => {
    getModels.mockResolvedValueOnce([binding])
    const panel = render(false)
    await flushPromises()
    expect(panel.get('select.inference-model').attributes('disabled')).toBeDefined()
    expect(panel.getComponent({ name: 'InferenceTest' }).props('canEdit')).toBe(false)
  })

  it('resets the selected model and ignores late responses after a credential change', async () => {
    let resolveLate!: (models: unknown[]) => void
    getModels.mockResolvedValueOnce([binding])
      .mockReturnValueOnce(new Promise(resolve => { resolveLate = resolve }))
      .mockResolvedValueOnce([{ ...binding, credential_id: 9, raw_model_name: 'vendor/new' }])
    const panel = render()
    await flushPromises()
    await panel.get('select.inference-model').setValue('vendor/a')
    await panel.setProps({ credentialId: 8 })
    await panel.setProps({ credentialId: 9 })
    await flushPromises()
    resolveLate([{ ...binding, credential_id: 8 }])
    await flushPromises()
    const select = panel.get('select.inference-model')
    expect(select.text()).not.toContain('vendor/a')
    expect(select.text()).toContain('vendor/new')
    expect(panel.getComponent({ name: 'InferenceTest' }).props()).toMatchObject({ credentialId: 9, model: '' })
  })
})
