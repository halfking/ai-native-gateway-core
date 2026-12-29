;(() => {
  const one = (selector) => document.querySelector(selector)
  const dispatch = window.testDispatch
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
    const end = performance.now() + 30000
    while (!check()) {
      expect(performance.now() < end, 'timeout ' + label)
      await new Promise((resolve) => setTimeout(resolve, 30))
    }
  }
  function dispatchTrace(id) {
    const local = models[id] === 'local'
    const { actions, request } = liveProbe(id)
    expect(request.status === 'success' && request.credential_id === (local ? 102 : 201), 'winner ' + id)
    const events = [...actions].sort((a, b) => a.seq - b.seq)
    const allowed = local ? [101, 102] : [201]
    expect(
      events.every(
        (a, i) =>
          a.request_id === id &&
          a.seq === i + 1 &&
          (!a.model || a.model === models[id]) &&
          (!a.credential_id || allowed.includes(a.credential_id)),
      ),
      'isolation ' + id,
    )
    const switches = events.filter((a) => a.action === 'node_switch')
    expect(
      local
        ? switches.length === 1 &&
            switches[0].from_credential_id === '101' &&
            switches[0].to_credential_id === '102' &&
            switches[0].reason === 'cred_switch'
        : switches.length === 0,
      'switch ' + id,
    )
    const attempts = allowed.flatMap((cred) =>
      ['node_enqueued', 'node_selected', 'upstream_request'].map((a) => a + cred),
    )
    if (local) attempts.splice(3, 0, 'node_switch102')
    const actual = events.filter((a) =>
      ['node_enqueued', 'node_selected', 'upstream_request', 'node_switch'].includes(a.action),
    )
    expect(actual.map((a) => a.action + a.credential_id).join() === attempts.join(), 'attempts ' + id)
    const names = events.map((a) => a.action)
    expect(
      names[0] === 'arrive' && names.includes('model_enqueued') && names.at(-1) === 'reply',
      'lifecycle ' + id,
    )
    return names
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
      if (dispatch) dispatchTrace(key)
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
        if (dispatch) {
          const body = await r.text()
          expect(
            r.status === 200 && JSON.parse(body).choices[0].message.content === 'winner-' + model,
            'response ' + id + ' ' + body.slice(0, 180),
          )
        } else expect(r.status === 503 && (await r.json()).error.code === 'executor_unavailable', 'response')
        expect(r.headers.get('X-Test-Sanitizer') === (model === 'local' ? null : 'called'), 'probe')
      }),
    )
    await wait(
      () =>
        ids.every((id) => row(id) && liveProbe(id).actions.some((a) => a.action === 'arrive')) && tracked(),
      'cards',
    )
    if (dispatch) {
      await wait(
        () => ids.every((id) => liveProbe(id).actions.some((a) => a.action === 'reply')),
        'terminal actions',
      )
    }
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
      if (dispatch) expect(plays[before][2].join() === dispatchTrace(id).join(), 'replay actions ' + id)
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
        if (dispatch) {
          await wait(
            () => draws.some(([, , edge, returning, path]) => returning && edge === path[0]),
            'return ' + id,
          )
          expect(draws.every(matches), 'draw trace ' + id)
          const samples = draws.map((d) => d[2])
          const local = models[id] === 'local'
          expect(
            local
              ? samples.includes('rail:local') && !samples.includes('rail:1')
              : samples.includes('rail:1') && !samples.includes('rail:local'),
            'security rail ' + id,
          )
          expect(samples.includes('rail:4') && samples.includes('back:4') === local, 'upstream retry ' + id)
          const timeline = [...document.querySelectorAll('[data-flow-trace]:not(.nested) [data-flow-event]')]
          expect(
            timeline.map((el) => el.dataset.flowEvent).join() === dispatchTrace(id).join(),
            'timeline ' + id,
          )
        }
        await wait(() => !active(), 'finish')
        verify(id)
      }
      expect(draws.length && draws.every(matches), 'draw trace ' + id)
    }
    for (const [index, id] of [...ids, ids[0]].entries()) {
      await playback(id, () => row(id).querySelector('.cp__item').click(), false)
      await playback(id, () => one('[data-flow-replay]').click(), index < 2)
    }
    window.liveResult =
      'PASS ' +
      JSON.stringify({
        record,
        plays: plays.map((p) => p.slice(0, 2)),
        actions: dispatch && ids.map(dispatchTrace),
      })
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
