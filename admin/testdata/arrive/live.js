;(() => {
  const one = (selector) => document.querySelector(selector)
  const models = { 'req-a': 'local', 'req-b': 'external' }
  const ids = Object.keys(models)
  const record = []
  const plays = []
  const draws = []
  window.addEventListener('live-play', (e) => {
    draws.length = 0
    plays.push(e.detail)
  })
  window.addEventListener('live-draw', (e) => draws.push(e.detail))
  const row = (id) => one(`[data-testid="client-open-page-${id}"]`)?.closest('.cp__row')
  const tracked = () => one('[data-factory-monitor] .request')?.title
  const active = () => one('[data-factory-monitor] [data-step].active')
  const station = () => one('[data-station="security"]')
  const skip = () => station()?.querySelector('.reading')?.innerText
  const expect = (ok, label) => {
    if (!ok) throw Error(label)
  }
  async function wait(check, label) {
    const end = performance.now() + 12000
    while (!check()) {
      expect(performance.now() < end, 'timeout ' + label)
      await new Promise((resolve) => setTimeout(resolve, 30))
    }
  }
  function verify(id) {
    expect(location.pathname === '/live' && one('.space canvas[data-ready=true]'), 'live page')
    const local = models[id] === 'local'
    expect(tracked() === id && station(), 'tracking ' + id)
    expect(
      local
        ? ['本地直连 · 已跳过', 'Local · skipped'].includes(skip())
        : !station().querySelector('.reading'),
      'station ' + id,
    )
    if (local) expect(station().querySelector('.reading').getBoundingClientRect().width > 0, 'hidden label')
    for (const key of ids) {
      const { request, actions } = liveProbe(key)
      expect(request?.model === models[key], 'card ' + key)
      const arrivals = actions.filter((a) => a.action === 'arrive')
      const a = arrivals[0]
      expect(arrivals.length === 1 && a.request_id === key, 'arrive ' + key)
      expect(
        models[key] === 'local' ? a.local_inference === 'true' : !('local_inference' in a),
        'store ' + key,
      )
    }
  }
  async function exercise() {
    await wait(
      () =>
        location.pathname === '/live' &&
        window.liveProbe?.(ids[0]).ready &&
        one('.space canvas[data-ready=true]'),
      'live WebGL',
    )
    await Promise.all(
      ids.map(async (id) => {
        const model = models[id]
        const r = await fetch('/v1/chat/completions', {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'X-Request-Id': id,
            'X-Local-Inference': 'true',
          },
          body: JSON.stringify({ model, messages: [{ role: 'user', content: 'audit' }] }),
        })
        expect(r.status === 503 && (await r.json()).error.code === 'executor_unavailable', 'response')
        expect(r.headers.get('X-Test-Sanitizer') === (model === 'local' ? null : 'called'), 'probe')
      }),
    )
    await wait(
      () =>
        ids.every((id) => row(id) && liveProbe(id).actions.some((a) => a.action === 'arrive')) && tracked(),
      'cards',
    )
    const newest = ids.find((id) => row(id) === one('.cp__row'))
    expect(newest && !one('[data-flow-replay]'), 'latest')
    verify(newest)
    record.push('latest ' + newest)
    async function playback(id, trigger, interrupt) {
      const before = plays.length
      trigger()
      await wait(() => plays.length > before, 'scene.play ' + id)
      const matches = ([key, bypass]) => key === id && bypass === (models[id] === 'local')
      expect(plays.length === before + 1 && matches(plays[before]), 'play trace ' + id)
      await wait(() => tracked() === id && active(), 'motion ' + id)
      verify(id)
      expect(
        document.querySelectorAll('.cp__row.is-active').length === 1 &&
          row(id).classList.contains('is-active') &&
          one('[data-flow-event=arrive]'),
        'selection',
      )
      if (one('.zoom__close')) one('.zoom__close').click()
      record.push(id + ':' + active().dataset.step)
      if (!interrupt) {
        await wait(() => !active(), 'finish')
        verify(id)
      }
      expect(draws.length && draws.every(matches), 'draw trace ' + id)
    }
    for (const [index, id] of [...ids, ids[0]].entries()) {
      await playback(id, () => row(id).querySelector('.cp__item').click(), false)
      await playback(id, () => one('[data-flow-replay]').click(), index < 2)
    }
    window.liveResult = 'PASS ' + JSON.stringify({ record, plays })
  }
  exercise().catch((e) => {
    window.liveResult =
      'FAIL ' +
      JSON.stringify([
        String(e),
        record,
        plays,
        draws.slice(-3),
        location.pathname,
        tracked(),
        skip(),
        document.body.innerText.slice(-320),
        window.liveProbe?.(ids[0]),
      ])
  })
  return 'started'
})()
