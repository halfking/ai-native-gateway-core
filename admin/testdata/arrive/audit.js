import { createApp, h, ref, nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import Station from '@web/components/live-topology/FactoryStation.vue'
import { gatewayTrace } from '@web/lib/gatewayTrace'
import zh from '@web/locales/zh-CN/liveTopology'
const rows = ref([])
const output = document.querySelector('#result')
const start = ref(false)
const source = new EventSource('/api/admin/live-stream')
const events = new Map()
let ready = false
source.onmessage = (event) => {
  const frame = JSON.parse(event.data)
  if (frame.type === 'initial_data') ready = true
  if (frame.type === 'request_lifecycle')
    for (const action of [frame.action].flat()) {
      if (action.action === 'arrive') events.set(action.request_id, action)
    }
}
async function run() {
  start.value = true
  try {
    const wait = async (check) => {
      for (let count = 0; count < 150; count++) {
        if (check()) return
        await new Promise((resolve) => setTimeout(resolve, 50))
      }
      throw Error('SSE timeout')
    }
    await wait(() => ready)
    const ids = ['local', 'external']
    const results = await Promise.all(
      ids.map(async (model) => {
        const response = await fetch('/v1/chat/completions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-Request-Id': model, 'X-Local-Inference': 'true' },
          body: JSON.stringify({ model, messages: [{ role: 'user', content: 'audit-test' }] }),
        })
        if (response.status !== 503 || (await response.json()).error.code !== 'executor_unavailable')
          throw Error('response ' + model)
        return response.headers.get('X-Test-Sanitizer')
      }),
    )
    await wait(() => ids.every((id) => events.has(id)))
    rows.value = ids.map((id) => ({ id, trace: gatewayTrace({}, [events.get(id)]) }))
    await nextTick()
    const devices = [...document.querySelectorAll('[data-station="security"]')]
    const reading = devices[0].querySelector('.reading')
    const rect = reading.getBoundingClientRect()
    if (
      rect.height <= 0 ||
      rect.width <= 0 ||
      rect.top < 0 ||
      rect.bottom >= devices[0].querySelector('.name').getBoundingClientRect().top ||
      reading.scrollWidth > reading.clientWidth ||
      document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2) !== reading
    )
      throw Error('reading hidden or overlapping')
    const labels = devices.map((node) => node.innerText)
    if (
      devices.length !== 2 ||
      devices.some((node) => !node.getBoundingClientRect().width || !node.innerText.includes('安全检查')) ||
      !labels[0].includes('本地直连 · 已跳过') ||
      labels[1].includes('跳过') ||
      results[0] !== null ||
      results[1] !== 'called' ||
      events.get('local').local_inference !== 'true' ||
      'local_inference' in events.get('external')
    )
      throw Error(JSON.stringify({ labels, results }))
    output.textContent = 'PASS ' + JSON.stringify({ labels, results, arrivals: [...events.values()] })
  } catch (error) {
    output.textContent = 'FAIL ' + error
  } finally {
    source.close()
  }
}
createApp({
  render() {
    return h('main', [
      h('button', { disabled: start.value, onClick: run }, 'Run concurrent admission'),
      ...rows.value.map((row) => h('p', [row.id, h(Station, { station: 'security', trace: row.trace })])),
    ])
  },
})
  .use(createI18n({ legacy: false, locale: 'zh', messages: { zh: { liveTopology: zh } } }))
  .mount('#app')
