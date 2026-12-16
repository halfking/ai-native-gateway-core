import type { Motion } from './flowSpace'

interface Point { x: number; y: number }
const distance = (a: Point, b: Point) => Math.hypot(a.x - b.x, a.y - b.y)

// Capture on the original target. Capturing every pointer on the canvas
// would also redirect ordinary taps on projected links and device buttons.
export function bindFlowControls(el: HTMLElement, move: (motion: Motion) => void, home: () => void) {
  const pointers = new Map<number, Point>()
  let start: Point
  let dragged = false
  const controller = new AbortController()
  const { signal } = controller
  el.addEventListener('pointerdown', e => {
    if (e.button !== 0 && e.button !== 2) return
    const here = { x: e.clientX, y: e.clientY }
    if (!pointers.size) {
      start = here
      dragged = false
    } else dragged = true
    pointers.set(e.pointerId, here)
    if (e.target instanceof Element) e.target.setPointerCapture(e.pointerId)
  }, { signal })

  el.addEventListener('pointermove', e => {
    const prev = pointers.get(e.pointerId)
    if (!prev) return
    const next = { x: e.clientX, y: e.clientY }
    if (!dragged && distance(next, start) < 5) return
    dragged = true
    el.classList.add('grabbing')
    pointers.set(e.pointerId, next)
    const dx = next.x - prev.x, dy = next.y - prev.y
    const w = el.clientWidth || 1, h = el.clientHeight || 1
    if (pointers.size === 2) {
      const other = [...pointers.values()].find(p => p !== next)!
      move({ zoom: Math.max(10, distance(other, next)) / Math.max(10, distance(other, prev)),
        x: dx / (2 * w), y: dy / (2 * h) })
    } else if (pointers.size === 1) {
      if (e.shiftKey || e.buttons === 2) move({ x: dx / w, y: dy / h })
      else move({ yaw: -dx * 4 / Math.min(w, 720), tilt: dy * 2.6 / h })
    }
  }, { signal })
  function release(e: PointerEvent) {
    if (!pointers.delete(e.pointerId)) return
    if (!pointers.size) el.classList.remove('grabbing')
  }
  for (const name of ['pointerup', 'pointercancel', 'lostpointercapture'] as const) {
    // The original target can disappear in an SSE update during a drag.
    el.ownerDocument.addEventListener(name, release, { signal, capture: true })
  }
  el.ownerDocument.defaultView?.addEventListener('blur', () => {
    pointers.clear()
    el.classList.remove('grabbing')
  }, { signal })
  el.addEventListener('click', e => {
    if (dragged && e.detail !== 0) {
      e.stopImmediatePropagation()
      e.preventDefault()
    }
  }, { capture: true, signal })
  el.addEventListener('contextmenu', e => e.preventDefault(), { signal })
  el.addEventListener('wheel', e => {
    if (!e.deltaY) return
    e.preventDefault()
    const factor = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? el.clientHeight : 1
    move({ zoom: Math.exp(Math.min(180, Math.max(-180, -e.deltaY * factor)) * .0016) })
  }, { signal, passive: false })

  const keys: Record<string, Motion> = {
    ArrowLeft: { yaw: .18 }, ArrowRight: { yaw: -.18 },
    ArrowUp: { tilt: .1 }, ArrowDown: { tilt: -.1 },
    '+': { zoom: 1.2 }, '=': { zoom: 1.2 }, '-': { zoom: 1 / 1.2 },
  }
  el.addEventListener('keydown', e => {
    if (e.ctrlKey || e.altKey || e.metaKey) return
    if (e.key === 'Home') home()
    else if (Object.hasOwn(keys, e.key)) move(keys[e.key])
    else return
    e.preventDefault()
  }, { signal })
  return () => controller.abort()
}
