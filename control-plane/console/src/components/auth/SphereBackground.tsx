import { useEffect, useRef } from 'react'

/**
 * Canvas-based rotating 3D particle sphere with 8 LLM family logo chips
 * embedded on the sphere surface. Per the Login/Auth motion spec:
 *
 *  - Fibonacci-distributed particles on a unit sphere (desktop 760 / mobile 380)
 *  - Slow Y-axis rotation + subtle X pitch wobble
 *  - Depth-driven perspective: near = bigger + brighter, far = smaller + dimmer
 *  - Per-particle twinkle (independent phase and speed, deep brightness
 *    swing so the dots read as blinking stars)
 *  - 8 family logo chips (OpenAI / Anthropic / Gemini / DeepSeek / Qwen /
 *    Z.ai / MiniMax / Grok) placed with fibonacci θ×3 for wider spread;
 *    depth-sorted so near chips overlap far chips; indigo shadow glow
 *  - prefers-reduced-motion: renders a single static frame, no rAF loop
 */

const LOGO_URLS: string[] = [
  '/images/llm/openai.svg',
  '/images/llm/anthropic.svg',
  '/images/llm/gemini-color.svg',
  '/images/llm/deepseek-color.svg',
  '/images/llm/qwen-color.svg',
  '/images/llm/zai.svg',
  '/images/llm/minimax-color.svg',
  '/images/llm/grok.svg'
]

interface Particle {
  x: number
  y: number
  z: number
  s: number
  tw: number
  hot: boolean
}

interface LogoChip {
  x: number
  y: number
  z: number
  img: HTMLImageElement
}

const GOLDEN = Math.PI * (3 - Math.sqrt(5))
const TAU = Math.PI * 2

function fib(i: number, n: number): [number, number, number] {
  const y = 1 - (i / Math.max(n - 1, 1)) * 2
  const rad = Math.sqrt(1 - y * y)
  const theta = GOLDEN * i
  return [Math.cos(theta) * rad, y, Math.sin(theta) * rad]
}

export function SphereBackground() {
  const canvasRef = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    const canvasEl = canvasRef.current
    if (!canvasEl) return
    const ctxMaybe = canvasEl.getContext('2d')
    if (!ctxMaybe) return
    const canvas: HTMLCanvasElement = canvasEl
    const ctx: CanvasRenderingContext2D = ctxMaybe

    const motionPreference = window.matchMedia('(prefers-reduced-motion: reduce)')
    const desktopViewport = window.matchMedia('(min-width: 960px)')
    let reduce = motionPreference.matches

    let width = 0
    let height = 0
    let dpr = 1
    let rafId = 0
    let mounted = true

    let particles: Particle[] = []
    let logoBases: Array<{ x: number; y: number; z: number; img: HTMLImageElement }> = []

    const images: HTMLImageElement[] = LOGO_URLS.map(src => {
      const img = new Image()
      img.src = src
      return img
    })

    function build() {
      const isMobile = width < 720
      const N = isMobile ? 380 : 760

      particles = []
      for (let i = 0; i < N; i++) {
        const [x, y, z] = fib(i, N)
        particles.push({
          x,
          y,
          z,
          s: 0.6 + Math.random() * 1.5,
          tw: Math.random() * TAU,
          hot: i % 17 === 0
        })
      }

      logoBases = []
      const M = images.length
      for (let i = 0; i < M; i++) {
        const yy = 1 - (i / Math.max(M - 1, 1)) * 2
        const rad = Math.sqrt(1 - yy * yy)
        const theta = GOLDEN * i * 3
        logoBases.push({
          x: Math.cos(theta) * rad,
          y: yy,
          z: Math.sin(theta) * rad,
          img: images[i]
        })
      }
    }

    function resize() {
      dpr = Math.min(window.devicePixelRatio || 1, 2)
      const rect = canvas.getBoundingClientRect()
      width = Math.max(rect.width, 1)
      height = Math.max(rect.height, 1)
      canvas.width = Math.floor(width * dpr)
      canvas.height = Math.floor(height * dpr)
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      build()
      if (reduce) renderOnce(0)
    }

    function project(x: number, y: number, z: number, ay: number, ax: number) {
      const cosY = Math.cos(ay)
      const sinY = Math.sin(ay)
      const x1 = x * cosY + z * sinY
      const z1 = -x * sinY + z * cosY
      const cosX = Math.cos(ax)
      const sinX = Math.sin(ax)
      const y2 = y * cosX - z1 * sinX
      const z2 = y * sinX + z1 * cosX
      return { x: x1, y: y2, z: z2 }
    }

    function draw(now: number) {
      const cx = width / 2
      const cy = height * 0.46
      const R = Math.min(width, height) * 0.34
      const ay = now * 0.00016
      const ax = Math.sin(now * 0.00009) * 0.28 + 0.34

      ctx.clearRect(0, 0, width, height)

      // Particles
      for (let i = 0; i < particles.length; i++) {
        const p = particles[i]
        const r = project(p.x, p.y, p.z, ay, ax)
        const depth = (r.z + 1) / 2
        const persp = 0.74 + depth * 0.48
        // Starry twinkle: each dot gets its own speed and a deep brightness
        // swing (pow curve keeps stars dim longer with sharper bright peaks),
        // so the field reads as blinking stars instead of a uniform pulse.
        const speed = 0.8 + ((p.tw * 7.13) % 1) * 1.7
        const blink = 0.5 + 0.5 * Math.sin(now * 0.004 * speed + p.tw)
        const tw = reduce ? 1 : 0.25 + 0.75 * Math.pow(blink, 1.6)
        const alpha = (0.08 + depth * 0.85) * tw
        const px = cx + r.x * R * persp
        const py = cy + r.y * R * persp
        const pr = p.s * (0.5 + depth * 0.95)
        ctx.fillStyle = p.hot
          ? `rgba(240,132,72,${alpha.toFixed(3)})`
          : `rgba(190,184,255,${alpha.toFixed(3)})`
        ctx.beginPath()
        ctx.arc(px, py, pr, 0, TAU)
        ctx.fill()
      }

      // Logo chips
      const chips: Array<LogoChip & { depth: number; px: number; py: number }> = []
      for (let i = 0; i < logoBases.length; i++) {
        const b = logoBases[i]
        if (!b.img.complete || b.img.naturalWidth === 0) continue
        const r = project(b.x, b.y, b.z, ay, ax)
        const depth = (r.z + 1) / 2
        chips.push({
          ...b,
          depth,
          px: cx + r.x * R * (0.74 + depth * 0.48),
          py: cy + r.y * R * (0.74 + depth * 0.48)
        })
      }
      chips.sort((a, b) => a.depth - b.depth)

      for (const c of chips) {
        const tw = reduce ? 1 : 0.85 + 0.15 * Math.sin(now * 0.0018 + c.px * 0.001)
        const chipR = 13 + c.depth * 9
        const alpha = (0.3 + c.depth * 0.7) * tw
        ctx.save()
        ctx.globalAlpha = alpha
        ctx.shadowColor = 'rgba(91,79,240,0.55)'
        ctx.shadowBlur = 6 + c.depth * 16
        ctx.fillStyle = '#ffffff'
        ctx.beginPath()
        ctx.arc(c.px, c.py, chipR, 0, TAU)
        ctx.fill()
        ctx.shadowBlur = 0
        // Draw the logo inside the chip. Slight padding.
        const imgSize = chipR * 1.35
        ctx.drawImage(c.img, c.px - imgSize / 2, c.py - imgSize / 2, imgSize, imgSize)
        ctx.restore()
      }
    }

    function frame(now: number) {
      if (!mounted || reduce || !desktopViewport.matches || document.hidden) return
      draw(now)
      rafId = requestAnimationFrame(frame)
    }

    function renderOnce(now: number) {
      draw(now)
    }

    // Wait for logo images to at least start loading, then kick off.
    function onLogoReady() {
      // Re-render current frame so newly-loaded logos appear.
      if (reduce && desktopViewport.matches && !document.hidden) renderOnce(0)
    }

    // The brand canvas is hidden on phones and background tabs. Keep a static
    // frame for reduced motion, and resume only while the canvas is visible.
    function syncVisibility() {
      cancelAnimationFrame(rafId)
      reduce = motionPreference.matches
      if (!desktopViewport.matches || document.hidden) return
      resize()
      if (!reduce) rafId = requestAnimationFrame(frame)
    }
    images.forEach(img => {
      if (!(img.complete && img.naturalWidth > 0)) {
        img.addEventListener('load', onLogoReady)
        img.addEventListener('error', onLogoReady)
      }
    })

    syncVisibility()
    window.addEventListener('resize', syncVisibility)
    document.addEventListener('visibilitychange', syncVisibility)
    motionPreference.addEventListener('change', syncVisibility)
    desktopViewport.addEventListener('change', syncVisibility)

    return () => {
      mounted = false
      cancelAnimationFrame(rafId)
      window.removeEventListener('resize', syncVisibility)
      document.removeEventListener('visibilitychange', syncVisibility)
      motionPreference.removeEventListener('change', syncVisibility)
      desktopViewport.removeEventListener('change', syncVisibility)
      images.forEach(img => {
        img.removeEventListener('load', onLogoReady)
        img.removeEventListener('error', onLogoReady)
      })
    }
  }, [])

  return (
    <canvas
      aria-hidden='true'
      className='bs-net pointer-events-none absolute inset-0'
      ref={canvasRef}
    />
  )
}
