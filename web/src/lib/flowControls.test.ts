import { afterEach, describe, expect, it, vi } from 'vitest'
import { bindFlowControls } from './flowControls'

function fixture() {
  const surface = document.createElement('div')
  const child = document.createElement('button')
  surface.append(child)
  document.body.append(surface)
  Object.defineProperty(surface, 'clientWidth', { value: 480 })
  Object.defineProperty(surface, 'clientHeight', { value: 500 })
  const move = vi.fn(), reset = vi.fn(), click = vi.fn()
  surface.addEventListener('click', click)
  const stop = bindFlowControls(surface, move, reset)
  function pointer(target: Element, type: string, id: number, x: number) {
    const evt = new MouseEvent(type, { bubbles: true, clientX: x, detail: 1 })
    Object.defineProperty(evt, 'pointerId', { value: id })
    target.setPointerCapture = vi.fn()
    target.dispatchEvent(evt)
  }
  return { surface, child, pointer, click, move, reset, stop }
}

describe('3D stage controls', () => {
  afterEach(() => { document.body.replaceChildren() })
  it('distinguishes a tap from a drag or pinch without eating keyboard activation', () => {
    const { surface, child, pointer, click, move, stop } = fixture()
    pointer(child, 'pointerdown', 1, 100)
    pointer(child, 'pointermove', 1, 102)
    pointer(child, 'pointerup', 1, 102)
    pointer(child, 'click', 1, 102)
    expect(click).toHaveBeenCalledOnce()
    expect(move).not.toHaveBeenCalled()
    pointer(child, 'pointerdown', 2, 100)
    pointer(surface, 'pointerdown', 3, 180)
    pointer(surface, 'pointermove', 3, 220)
    expect(move).toHaveBeenLastCalledWith(expect.objectContaining({ zoom: 1.5 }))
    pointer(surface, 'pointerup', 3, 220)
    pointer(child, 'pointerup', 2, 100)
    pointer(child, 'click', 2, 100)
    expect(click).toHaveBeenCalledOnce()
    child.click()
    expect(click).toHaveBeenCalledTimes(2)
    stop()
  })
  it('releases drags if a live update removes the original target', () => {
    const { surface, child, pointer, move, stop } = fixture()
    pointer(child, 'pointerdown', 1, 50)
    pointer(child, 'pointermove', 1, 70)
    child.remove()
    pointer(document.body, 'pointerup', 1, 80)
    expect(surface.classList.contains('grabbing')).toBe(false)
    pointer(surface, 'pointerdown', 2, 130)
    pointer(surface, 'pointermove', 2, 180)
    expect(move).toHaveBeenLastCalledWith(expect.objectContaining({ yaw: expect.any(Number) }))
    window.dispatchEvent(new Event('blur'))
    expect(surface.classList.contains('grabbing')).toBe(false)
    stop()
    pointer(surface, 'pointermove', 2, 200)
    expect(move).toHaveBeenCalledTimes(2)
  })
})
