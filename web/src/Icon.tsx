const paths = {
  key: 'M14 14a6.5 6.5 0 1 0-4-5L2 17v5h5v-3h3v-3l2-2zM16 7h.1',
  pipe: 'M3 6a2 2 0 1 0 4 0 2 2 0 0 0-4 0M17 18a2 2 0 1 0 4 0 2 2 0 0 0-4 0M7 6h10a3 3 0 0 1 0 6H7a3 3 0 1 0 0 6h10',
  box: 'm12 2 9 5v10l-9 5-9-5V7zM3 7l9 5 9-5M12 12v10M7.5 4.5l9 5',
  exit: 'M10 4H4v16h6M9 12h12m-4-4 4 4-4 4',
  trash: 'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
  chev: 'm9 6 6 6-6 6',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
  pulse: 'M2 12h5l3-8 4 16 3-8h5',
  close: 'M6 6l12 12M18 6 6 18',
  copy: 'M10 8h9a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2v-9a2 2 0 0 1 2-2ZM15 5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2',
  refresh: 'M20 10a8.2 8.2 0 0 0-14-4L3 9m0-5v5h5m-4 5a8.2 8.2 0 0 0 14 4l3-3m0 5v-5h-5',
  plus: 'M12 5v14M5 12h14',
  check: 'm4 12 5 5 11-11',
}

export function Icon({ name }: { name: keyof typeof paths }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinejoin="round"
      strokeLinecap="round"
    >
      <path d={paths[name]} />
    </svg>
  )
}

function Planet({ side }: { side: 0 | 1 }) {
  const star = (
    <svg className="star" viewBox="0 0 60 72">
      <path d="M30 0Q32 34 60 36Q32 38 30 72Q28 38 0 36Q28 34 30 0Z" fill="currentColor" />
    </svg>
  )
  return (
    <div className={'art ' + (side ? 'right' : 'left')} aria-hidden="true">
      <span className={'orb mainOrb c' + side} />
      <span className={'orb satellite c' + (1 - side)} />
      <span className="orb tiny c2" />
      {star}
      {star}
      <svg className="track" viewBox="0 0 200 100">
        <defs>
          <linearGradient id={'ring' + side} x2=".15" y2="1">
            <stop stopColor="#5798bf" />
            <stop offset=".2" stopColor="white" />
            <stop offset=".47" stopColor="#7892b8" />
            <stop offset=".64" stopColor="#ecfbff" />
            <stop offset=".85" stopColor="#fff" />
            <stop offset="1" stopColor="#7189b2" />
          </linearGradient>
        </defs>
        <g transform="rotate(-21 100 50)">
          <path
            d="M52 34C-82 53 99 87 184 59Q224 41 148 34C220 46 190 67 93 65C-4 64-19 47 52 34"
            fill={'url(#ring' + side + ')'}
          />
        </g>
      </svg>
    </div>
  )
}

export function Title({ text }: { text: string }) {
  return (
    <div className="sky">
      <Planet side={0} />
      <h1 tabIndex={-1}>{text}</h1>
      <Planet side={1} />
    </div>
  )
}

export function Refresh({ onClick, busy, result }: { onClick: () => void; busy?: boolean; result?: string }) {
  return (
    <button className="refresh" onClick={onClick} aria-label="刷新" aria-busy={busy}>
      <Icon name={result === '已刷新' ? 'check' : 'refresh'} />
      <span>{busy ? '刷新中' : result || '刷新'}</span>
    </button>
  )
}
