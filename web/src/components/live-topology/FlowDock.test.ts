import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import type { PanelEntry } from '../../composables/useLiveTopology'
import en from '../../locales/en-US/liveTopology'
import FlowDock from './FlowDock.vue'

enableAutoUnmount(afterEach)

function entry(requestId: string, status: string, errorKind?: string): PanelEntry {
  return { requestId, status, errorKind, client: 'cli', provider: 'vendor', nodeId: '7', model: 'test', ts: '', isProbe: false }
}

function mountDock(width = 1080) {
  const providers = [entry('ok', 'success'), entry('fail', 'failure'), entry('limited', 'rate_limited')]
  const clients = [...providers, entry('new', 'in_progress'), entry('idle-1', 'failure'), entry('2', 'idle'), entry('3', 'failure', 'no_traffic_x')]
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: { liveTopology: en as never } } })
  const dock = mount(FlowDock, {
    attachTo: document.body,
    props: { clients, providers, width },
    slots: { left: '<button>request</button>', right: '<button>response</button>' },
    global: { plugins: [i18n] },
  })
  const left = dock.get('[data-testid="flow-dock-left"]')
  const right = dock.get('[data-testid="flow-dock-right"]')
  return { dock, left, right }
}

describe('FlowDock', () => {
  it('keeps the routing count live while folded and shows its events or empty state in one drawer', async () => {
    const { dock } = mountDock()
    const routing = dock.get('[data-testid="flow-dock-routing"]')
    const drawer = dock.get('#' + routing.attributes('aria-controls'))
    expect(routing.attributes('aria-expanded')).toBe('false')
    expect(drawer.isVisible()).toBe(false)
    expect(routing.get('.total').text()).toBe('0')
    await dock.setProps({ decisions: [{ seq: 1, action: 'auth', stage_category: 'routing' }] })
    expect(routing.attributes('aria-label')).toContain(en.decision.title)
    expect(routing.get('.total').text()).toBe('1')
    await routing.trigger('click')
    expect(drawer.find('[data-testid="decisions-toggle"]').exists()).toBe(false)
    expect(drawer.get('.decisions__row').isVisible()).toBe(true)
    expect(drawer.text()).toContain(en.decision.action.auth)
    await dock.setProps({ decisions: [] })
    expect(drawer.get('.decisions__empty').text()).toContain(en.decision.empty)
    await routing.trigger('click')
    expect(drawer.isVisible()).toBe(false)
  })

  it('shares the left drawer with routing and restores focus on Escape', async () => {
    const { dock, left, right } = mountDock()
    const routing = dock.get('[data-testid="flow-dock-routing"]')
    await left.trigger('click')
    await right.trigger('click')
    await routing.trigger('click')
    expect(left.attributes('aria-expanded')).toBe('false')
    expect(right.attributes('aria-expanded')).toBe('true')
    expect(routing.attributes('aria-expanded')).toBe('true')
    await left.trigger('click')
    expect(routing.attributes('aria-expanded')).toBe('false')
    await routing.trigger('click')
    await dock.setProps({ width: 382 })
    expect(right.attributes('aria-expanded')).toBe('false')
    expect(routing.attributes('aria-expanded')).toBe('true')
    await right.trigger('click')
    expect(routing.attributes('aria-expanded')).toBe('false')
    await routing.trigger('click')
    expect(right.attributes('aria-expanded')).toBe('false')
    await dock.get('.decisions').trigger('keydown', { key: 'Escape' })
    expect(routing.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(routing.element)
    expect(dock.emitted('collapse')).toEqual([['left'], ['left'], ['right'], ['right']])
  })

  it('counts only real entries, distinguishes failures from limits and updates while closed', async () => {
    const { dock, left, right } = mountDock()
    expect(left.get('.total').text()).toBe('4')
    expect(left.text()).toContain('In progress 1')
    expect(right.get('.total').text()).toBe('3')
    expect(right.attributes('aria-label')).toContain('Failure 1')
    expect(right.attributes('aria-label')).toContain('Rate limited 1')
    expect(left.get('.strip').findAll('i')).toHaveLength(4)
    await dock.setProps({ clients: [], providers: [entry('idle', 'idle')] })
    expect(left.get('.total').text()).toBe('0')
    expect(right.get('.total').text()).toBe('0')
    expect(right.get('.strip').findAll('i')).toHaveLength(0)
  })

  it('allows independent desktop lists and returns focus to the owning toggle on Escape', async () => {
    const { dock, left, right } = mountDock()
    await left.trigger('click')
    await right.trigger('click')
    const list = dock.get('#' + left.attributes('aria-controls'))
    expect(list.isVisible()).toBe(true)
    await list.get('button').trigger('keydown', { key: 'Escape' })
    expect(left.attributes('aria-expanded')).toBe('false')
    expect(right.attributes('aria-expanded')).toBe('true')
    expect(document.activeElement).toBe(left.element)
    expect(dock.emitted('collapse')).toEqual([['left']])
  })

  it('keeps the most recently opened list on resize and switches sides on a narrow plot', async () => {
    const { dock, left, right } = mountDock()
    await right.trigger('click')
    await left.trigger('click')
    await dock.setProps({ width: 382 })
    expect(left.attributes('aria-expanded')).toBe('true')
    expect(right.attributes('aria-expanded')).toBe('false')
    await right.trigger('click')
    expect(left.attributes('aria-expanded')).toBe('false')
    expect(right.attributes('aria-expanded')).toBe('true')
    expect(dock.emitted('collapse')).toEqual([['right'], ['left']])
  })
})

it('separates a budget stop from actual rate limits on the folded card', async () => {
  const { dock, left } = mountDock()
  await dock.setProps({ clients: [entry('budget', 'rate_limited', 'tenant_budget_exceeded'), entry('limit', 'rate_limited', 'key_throttled')] })
  expect(left.attributes('aria-label')).toContain('Rate limited 1')
  expect(left.text()).toContain(en.flow.blockedHere + ' 1')
  expect(left.attributes('aria-label')).toContain(en.flow.blockedHere + ' 1')
  expect(left.get('.total').text()).toBe('2')
})
