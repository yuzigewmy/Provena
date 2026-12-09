import { useEffect, useRef } from 'react'

type Meteor = {
  x: number
  y: number
  vx: number
  vy: number
  length: number
  width: number
  life: number
  ttl: number
  color: string
}
type Star = { x: number; y: number; r: number; phase: number; speed: number; color: string }

const reducedMotionQuery = '(prefers-reduced-motion: reduce)'
const fallbackPalette = ['43, 138, 198', '24, 160, 176', '92, 118, 214', '38, 168, 148', '126, 104, 206']

function readPalette() {
  const raw = getComputedStyle(document.documentElement).getPropertyValue('--meteor-palette').trim()
  const colors = raw.split('|').map((item) => item.trim()).filter((item) => /^\d+\s*,\s*\d+\s*,\s*\d+$/.test(item))
  return colors.length ? colors : fallbackPalette
}

const pick = <T,>(items: readonly T[]) => items[Math.floor(Math.random() * items.length)]

/**
 * Decorative multi-coloured meteor shower drawn behind the top bar.
 * The canvas never receives pointer events, pauses while the tab is hidden,
 * and renders nothing for users who prefer reduced motion.
 */
export function MeteorEffect({ enabled }: { enabled: boolean }) {
  const canvasRef = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas || !enabled) return
    const context = canvas.getContext('2d')
    if (!context) return
    const ctx: CanvasRenderingContext2D = context
    const motion = window.matchMedia(reducedMotionQuery)

    let width = 0
    let height = 0
    let meteors: Meteor[] = []
    let stars: Star[] = []
    let palette = readPalette()
    let frame = 0
    let last = 0
    let nextSpawn = 0

    function makeStars() {
      const count = Math.round(Math.min(70, Math.max(14, width / 26)))
      stars = Array.from({ length: count }, () => ({
        x: Math.random() * width,
        y: Math.random() * height * 0.75,
        r: 0.5 + Math.random() * 0.9,
        phase: Math.random() * Math.PI * 2,
        speed: 0.8 + Math.random() * 1.8,
        color: pick(palette),
      }))
    }

    function spawnMeteor(): Meteor {
      const angle = 0.3 + Math.random() * 0.26 // radians below horizontal, travelling right → left
      const speed = 420 + Math.random() * 420
      const ttl = 0.9 + Math.random() * 0.9
      return {
        x: width * (0.25 + Math.random() * 0.95),
        y: -10 + Math.random() * height * 0.35,
        vx: -Math.cos(angle) * speed,
        vy: Math.sin(angle) * speed,
        length: 70 + Math.random() * 110,
        width: 1.2 + Math.random() * 1.2,
        life: 0,
        ttl,
        color: pick(palette),
      }
    }

    function resize() {
      const rect = canvas!.getBoundingClientRect()
      const ratio = Math.min(window.devicePixelRatio || 1, 2)
      width = Math.max(1, Math.round(rect.width))
      height = Math.max(1, Math.round(rect.height))
      canvas!.width = Math.round(width * ratio)
      canvas!.height = Math.round(height * ratio)
      ctx.setTransform(ratio, 0, 0, ratio, 0, 0)
      meteors = Array.from({ length: Math.round(Math.min(5, Math.max(2, width / 260))) }, () => {
        const meteor = spawnMeteor()
        meteor.life = Math.random() * meteor.ttl * 0.5
        meteor.x += meteor.vx * meteor.life
        meteor.y += meteor.vy * meteor.life
        return meteor
      })
      makeStars()
    }

    function draw(now: number) {
      frame = requestAnimationFrame(draw)
      const dt = Math.min(0.05, last ? (now - last) / 1000 : 0.016)
      last = now
      const seconds = now / 1000
      ctx.clearRect(0, 0, width, height)

      for (const star of stars) {
        const alpha = 0.12 + 0.38 * (0.5 + 0.5 * Math.sin(seconds * star.speed + star.phase))
        ctx.fillStyle = `rgba(${star.color}, ${alpha})`
        ctx.beginPath()
        ctx.arc(star.x, star.y, star.r, 0, Math.PI * 2)
        ctx.fill()
      }

      const maxMeteors = Math.round(Math.min(12, Math.max(4, width / 110)))
      if (now >= nextSpawn && meteors.length < maxMeteors) {
        meteors.push(spawnMeteor())
        nextSpawn = now + 160 + Math.random() * 560
      }

      ctx.lineCap = 'round'
      meteors = meteors.filter((meteor) => meteor.life < meteor.ttl && meteor.x > -meteor.length && meteor.y < height + meteor.length)
      for (const meteor of meteors) {
        meteor.life += dt
        meteor.x += meteor.vx * dt
        meteor.y += meteor.vy * dt
        const progress = meteor.life / meteor.ttl
        const fade = progress < 0.15 ? progress / 0.15 : progress > 0.65 ? Math.max(0, (1 - progress) / 0.35) : 1
        const speed = Math.hypot(meteor.vx, meteor.vy)
        const tailX = meteor.x - (meteor.vx / speed) * meteor.length
        const tailY = meteor.y - (meteor.vy / speed) * meteor.length

        const tail = ctx.createLinearGradient(meteor.x, meteor.y, tailX, tailY)
        tail.addColorStop(0, `rgba(${meteor.color}, ${0.95 * fade})`)
        tail.addColorStop(0.35, `rgba(${meteor.color}, ${0.42 * fade})`)
        tail.addColorStop(1, `rgba(${meteor.color}, 0)`)
        ctx.strokeStyle = tail
        ctx.lineWidth = meteor.width
        ctx.beginPath()
        ctx.moveTo(meteor.x, meteor.y)
        ctx.lineTo(tailX, tailY)
        ctx.stroke()

        const glow = ctx.createRadialGradient(meteor.x, meteor.y, 0, meteor.x, meteor.y, meteor.width * 4)
        glow.addColorStop(0, `rgba(255, 255, 255, ${0.9 * fade})`)
        glow.addColorStop(0.35, `rgba(${meteor.color}, ${0.75 * fade})`)
        glow.addColorStop(1, `rgba(${meteor.color}, 0)`)
        ctx.fillStyle = glow
        ctx.beginPath()
        ctx.arc(meteor.x, meteor.y, meteor.width * 4, 0, Math.PI * 2)
        ctx.fill()
      }
    }

    function start() {
      cancelAnimationFrame(frame)
      last = 0
      if (motion.matches || document.hidden) {
        ctx.clearRect(0, 0, width, height)
        return
      }
      frame = requestAnimationFrame(draw)
    }

    const themeObserver = new MutationObserver(() => {
      palette = readPalette()
      makeStars()
    })
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-workbench-theme'] })
    const sizeObserver = new ResizeObserver(() => resize())
    sizeObserver.observe(canvas)
    const onVisibility = () => start()
    document.addEventListener('visibilitychange', onVisibility)
    motion.addEventListener('change', start)

    resize()
    start()
    return () => {
      cancelAnimationFrame(frame)
      themeObserver.disconnect()
      sizeObserver.disconnect()
      document.removeEventListener('visibilitychange', onVisibility)
      motion.removeEventListener('change', start)
    }
  }, [enabled])

  if (!enabled) return null
  return <canvas ref={canvasRef} className="meteor-layer" aria-hidden="true" />
}
