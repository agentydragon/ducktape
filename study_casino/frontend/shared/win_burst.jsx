import { useEffect, useState } from "react";
import { COLORS } from "./theme.js";

const WIN_PARTICLE_COUNT = 28;
const WIN_GLYPHS = ["◆", "★", "♦", "♠", "$", "✦", "♥"];

export function WinBurst({ amount }) {
  const [done, setDone] = useState(false);

  useEffect(() => {
    const id = setTimeout(() => setDone(true), 2400);
    return () => clearTimeout(id);
  }, []);

  if (done) return null;

  const particles = Array.from({ length: WIN_PARTICLE_COUNT }, (_, i) => {
    const angle = (Math.PI * 2 * i) / WIN_PARTICLE_COUNT + (Math.random() - 0.5) * 0.4;
    const dist = 140 + Math.random() * 200;
    const dx = Math.cos(angle) * dist;
    const dy = Math.sin(angle) * dist - 90;
    const rot = (Math.random() - 0.5) * 720;
    const delay = Math.random() * 0.18;
    const dur = 1.6 + Math.random() * 0.5;
    const size = 18 + Math.floor(Math.random() * 18);
    const glyph = WIN_GLYPHS[Math.floor(Math.random() * WIN_GLYPHS.length)];
    const goldenTone = Math.random() > 0.35;
    return { dx, dy, rot, delay, dur, size, glyph, goldenTone };
  });

  return (
    <div
      style={{
        position: "fixed",
        inset: 0,
        pointerEvents: "none",
        overflow: "hidden",
        zIndex: 100,
      }}
    >
      <div
        style={{
          position: "absolute",
          inset: 0,
          background: `radial-gradient(circle at center, ${COLORS.goldBright}, transparent 70%)`,
          animation: "win-flash 0.9s ease-out forwards",
        }}
      />
      <div
        style={{
          position: "absolute",
          top: "50%",
          left: "50%",
          width: 120,
          height: 120,
          marginLeft: -60,
          marginTop: -60,
          borderRadius: "50%",
          border: `3px solid ${COLORS.goldBright}`,
          boxShadow: `0 0 40px ${COLORS.goldBright}`,
          animation: "win-ring 1s ease-out forwards",
        }}
      />
      <div
        style={{
          position: "absolute",
          top: "50%",
          left: "50%",
          width: 0,
          height: 0,
        }}
      >
        {particles.map((p, i) => (
          <span
            key={i}
            style={{
              position: "absolute",
              left: 0,
              top: 0,
              fontSize: p.size,
              fontFamily: "'Playfair Display', Georgia, serif",
              fontWeight: 700,
              color: p.goldenTone ? COLORS.goldBright : COLORS.rose,
              textShadow: `0 0 8px ${p.goldenTone ? COLORS.gold : COLORS.rose}`,
              animation: `win-particle ${p.dur}s cubic-bezier(0.2, 0.6, 0.4, 1) ${p.delay}s forwards`,
              willChange: "transform, opacity",
              "--dx": `${p.dx}px`,
              "--dy": `${p.dy}px`,
              "--rot": `${p.rot}deg`,
            }}
          >
            {p.glyph}
          </span>
        ))}
      </div>
      <div
        className="display-font"
        style={{
          position: "absolute",
          top: "50%",
          left: "50%",
          transform: "translate(-50%, -50%)",
          fontSize: 56,
          fontWeight: 900,
          color: COLORS.goldBright,
          textShadow: `0 0 30px ${COLORS.goldBright}, 0 0 12px ${COLORS.goldBright}, 0 4px 8px rgba(0,0,0,0.6)`,
          letterSpacing: "0.05em",
          whiteSpace: "nowrap",
          animation: "win-text-pop 1.8s cubic-bezier(0.2, 0.7, 0.3, 1) forwards",
        }}
      >
        +{amount.toLocaleString()} <span style={{ fontSize: 24, color: COLORS.rose }}>tokens</span>
      </div>
    </div>
  );
}
