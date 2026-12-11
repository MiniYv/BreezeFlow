import { useEffect, useState } from "react";
import "../splash.css";

export function SplashScreen({ onDone }: { onDone: () => void }) {
  const [done, setDone] = useState(false);

  useEffect(() => {
    const fade = setTimeout(() => setDone(true), 4700);
    const finish = setTimeout(onDone, 5400);
    return () => {
      clearTimeout(fade);
      clearTimeout(finish);
    };
  }, [onDone]);

  return (
    <div className={`splash-root ${done ? "splash-done" : ""}`} aria-hidden="true">
      <svg className="splash-stage" viewBox="0 0 760 260" fill="none" xmlns="http://www.w3.org/2000/svg">
        <defs>
          <linearGradient id="splash-rainbow" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stopColor="#ff2d78" />
            <stop offset="18%" stopColor="#ff8a00" />
            <stop offset="36%" stopColor="#ffd600" />
            <stop offset="54%" stopColor="#1fd65f" />
            <stop offset="72%" stopColor="#2f8cff" />
            <stop offset="90%" stopColor="#9b5cff" />
            <stop offset="100%" stopColor="#ff2d78" />
          </linearGradient>
          <radialGradient id="splash-glow" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="#c4b5fd" stopOpacity="0.55" />
            <stop offset="100%" stopColor="#c4b5fd" stopOpacity="0" />
          </radialGradient>
        </defs>

        <ellipse cx="380" cy="130" rx="330" ry="110" fill="url(#splash-glow)" className="splash-glow" />

        <text
          x="380"
          y="150"
          textAnchor="middle"
          dominantBaseline="middle"
          fontFamily="'Great Vibes', cursive"
          fontSize="150"
          stroke="url(#splash-rainbow)"
          strokeWidth="2.5"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="splash-signature"
        >
          BreezeFlow
        </text>

        <text
          x="380"
          y="150"
          textAnchor="middle"
          dominantBaseline="middle"
          fontFamily="'Great Vibes', cursive"
          fontSize="150"
          fill="url(#splash-rainbow)"
          className="splash-fill"
        >
          BreezeFlow
        </text>
      </svg>
    </div>
  );
}
