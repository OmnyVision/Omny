import { useRef, useState } from 'react'

interface Point {
  clock: number
  value: number
}

type Props = {
  points: Point[]
  height?: number
  unit?: string
  color?: string
  threshold?: number
}

export default function LineChart({
  points,
  height = 200,
  unit = '',
  color = '#24bd6b',
  threshold,
}: Props) {
  const [hover, setHover] = useState<{ x: number; point: Point } | null>(null)
  const svgRef = useRef<SVGSVGElement>(null)

  if (points.length === 0) {
    return (
      <div className="flex h-40 items-center justify-center text-sm text-[#8b949e]">
        No data
      </div>
    )
  }

  const width = 800
  const pad = 28
  const values = points.map((p) => p.value)
  const min = Math.min(...values)
  const max = Math.max(...values)
  const range = max - min || 1
  const clocks = points.map((p) => p.clock)
  const minT = Math.min(...clocks)
  const maxT = Math.max(...clocks)
  const tRange = maxT - minT || 1

  const x = (clock: number) => pad + ((clock - minT) / tRange) * (width - 2 * pad)
  const y = (value: number) => height - pad - ((value - min) / range) * (height - 2 * pad)

  const coords = points.map((p) => ({ x: x(p.clock), y: y(p.value) }))
  const line = coords.map((c, i) => `${i === 0 ? 'M' : 'L'}${c.x.toFixed(1)},${c.y.toFixed(1)}`).join(' ')
  const area = `${line} L${coords[coords.length - 1].x.toFixed(1)},${height - pad} L${coords[0].x.toFixed(1)},${height - pad} Z`

  // Горизонтальные gridlines (4 линии).
  const gridlines = [0, 1, 2, 3].map((i) => {
    const v = min + (range * i) / 3
    return { v, y: y(v) }
  })

  const onMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect) return
    const px = ((e.clientX - rect.left) / rect.width) * width
    // Ближайшая точка по X.
    let nearest = points[0]
    let best = Infinity
    for (const p of points) {
      const d = Math.abs(x(p.clock) - px)
      if (d < best) {
        best = d
        nearest = p
      }
    }
    setHover({ x: x(nearest.clock), point: nearest })
  }

  return (
    <div className="relative">
      <svg
        ref={svgRef}
        viewBox={`0 0 ${width} ${height}`}
        className="h-auto w-full"
        onMouseMove={onMove}
        onMouseLeave={() => setHover(null)}
      >
        <defs>
          <linearGradient id={`area-${color.replace('#', '')}`} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={color} stopOpacity="0.25" />
            <stop offset="100%" stopColor={color} stopOpacity="0" />
          </linearGradient>
        </defs>

        {gridlines.map((g, i) => (
          <g key={i}>
            <line x1={pad} y1={g.y} x2={width - pad} y2={g.y} stroke="#2c3536" strokeWidth="1" />
            <text x={pad - 6} y={g.y + 3} textAnchor="end" fontSize="9" fill="#68736f">
              {g.v.toFixed(1)}
            </text>
          </g>
        ))}

        {threshold !== undefined && (
          <line
            x1={pad}
            y1={y(threshold)}
            x2={width - pad}
            y2={y(threshold)}
            stroke="#ffbd69"
            strokeDasharray="5 5"
            opacity="0.7"
          />
        )}

        <path d={area} fill={`url(#area-${color.replace('#', '')})`} />
        <path d={line} fill="none" stroke={color} strokeWidth="2" />

        {hover && (
          <g>
            <line x1={hover.x} y1={pad} x2={hover.x} y2={height - pad} stroke="#3a4346" strokeWidth="1" />
            <circle cx={hover.x} cy={y(hover.point.value)} r="4" fill={color} />
          </g>
        )}

        <text x={pad} y={height - 8} fontSize="10" fill="#68736f">
          {new Date(minT * 1000).toLocaleTimeString()}
        </text>
        <text x={width - pad} y={height - 8} textAnchor="end" fontSize="10" fill="#68736f">
          {new Date(maxT * 1000).toLocaleTimeString()}
        </text>
      </svg>

      {hover && (
        <div
          className="pointer-events-none absolute rounded border border-[#2e3238] bg-[#1a1d21] px-2 py-1 text-xs text-[#edf0ee]"
          style={{
            left: `${(hover.x / width) * 100}%`,
            top: 0,
            transform: 'translateX(-50%)',
          }}
        >
          {hover.point.value.toLocaleString()}
          {unit && <span className="text-[#8b949e]"> {unit}</span>}
          <div className="text-[#8b949e]">
            {new Date(hover.point.clock * 1000).toLocaleString()}
          </div>
        </div>
      )}
    </div>
  )
}
