/* Shared helpers for the Ocenka PRO UI kit screens. Loaded before screens. */
window.NS = window.OcenkaPRODesignSystem_7e0e51;

/* Lucide icon as a React node. Icons are materialized after each render. */
window.Icon = function Icon({ n, size = 18, color, strokeWidth = 2, style }) {
  return React.createElement('i', {
    'data-lucide': n,
    style: { display: 'inline-flex', width: size, height: size, color, ...style },
    'data-sw': strokeWidth,
  });
};

window.materializeIcons = function () {
  if (window.lucide) window.lucide.createIcons();
};

window.safeJsonParse = function safeJsonParse(value, fallback = null) {
  try {
    const parsed = JSON.parse(value);
    return parsed == null ? fallback : parsed;
  } catch {
    return fallback;
  }
};

window.readLocalJson = function readLocalJson(key, fallback = null) {
  try {
    return window.safeJsonParse(window.localStorage.getItem(key), fallback);
  } catch {
    return fallback;
  }
};

window.writeLocalJson = function writeLocalJson(key, value) {
  try {
    window.localStorage.setItem(key, JSON.stringify(value));
    return true;
  } catch {
    return false;
  }
};

window.safeExternalUrl = function safeExternalUrl(value) {
  try {
    const url = new URL(String(value || ''), window.location.href);
    return ['http:', 'https:'].includes(url.protocol) ? url.href : '';
  } catch {
    return '';
  }
};

window.safeFileName = function safeFileName(value, fallback = 'download') {
  const cleaned = String(value || '')
    .replace(/[<>:"/\\|?*\u0000-\u001f]/g, '-')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 120);
  return cleaned || fallback;
};

window.downloadBlob = function downloadBlob(blob, fileName) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  try {
    link.href = url;
    link.download = window.safeFileName(fileName);
    document.body.appendChild(link);
    link.click();
  } finally {
    link.remove();
    URL.revokeObjectURL(url);
  }
};

/* Section header used at the top of each screen. */
window.PageHead = function PageHead({ title, subtitle, actions }) {
  return (
    <div className="ock-page-head">
      <div className="ock-page-head__main">
        <h1 className="ock-page-head__title">{title}</h1>
        {subtitle ? <p className="ock-page-head__subtitle">{subtitle}</p> : null}
      </div>
      {actions ? <div className="ock-page-head__actions">{actions}</div> : null}
    </div>
  );
};

/* Small labelled field for read-only detail grids. */
window.DetailField = function DetailField({ label, value, mono }) {
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
      <span style={{ fontSize: 'var(--text-xs)', fontWeight: 600, textTransform: 'uppercase', letterSpacing: '.04em', color: 'var(--text-muted)' }}>{label}</span>
      <span style={{ fontSize: 'var(--text-md)', color: 'var(--text-strong)', fontWeight: 500, fontFamily: mono ? 'var(--font-mono)' : 'inherit' }}>{value}</span>
    </div>
  );
};

window.HelpTip = function HelpTip({ title, text, side = 'top' }) {
  const [open, setOpen] = React.useState(false);
  const isBottom = side === 'bottom';
  const isLeft = side === 'left';
  return (
    <span
      style={{ position:'relative', display:'inline-flex', verticalAlign:'middle' }}
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
      onFocus={() => setOpen(true)}
      onBlur={() => setOpen(false)}
    >
      <button
        type="button"
        aria-label={title || 'Подсказка'}
        onClick={() => setOpen((value) => !value)}
        style={{
          width:20,
          height:20,
          border:'1px solid var(--border-subtle)',
          borderRadius:'50%',
          background:'var(--surface-card)',
          color:'var(--text-muted)',
          display:'inline-flex',
          alignItems:'center',
          justifyContent:'center',
          cursor:'pointer',
          padding:0,
        }}
      >
        <span
          aria-hidden="true"
          style={{
            display:'inline-flex',
            alignItems:'center',
            justifyContent:'center',
            width:'100%',
            height:'100%',
            fontSize:12,
            lineHeight:1,
            fontWeight:800,
            color:'currentColor',
          }}
        >
          ?
        </span>
      </button>
      {open ? (
        <span
          role="tooltip"
          style={{
            position:'absolute',
            zIndex:90,
            width:280,
            left:isLeft ? 'auto' : '50%',
            right:isLeft ? 26 : 'auto',
            top:isBottom ? 26 : 'auto',
            bottom:isBottom ? 'auto' : 26,
            transform:isLeft ? 'none' : 'translateX(-50%)',
            background:'var(--neutral-900)',
            color:'#fff',
            borderRadius:'var(--radius-md)',
            boxShadow:'var(--shadow-lg)',
            padding:'10px 12px',
            pointerEvents:'none',
          }}
        >
          {title ? <span style={{ display:'block', fontWeight:800, fontSize:'var(--text-xs)', marginBottom:4 }}>{title}</span> : null}
          <span style={{ display:'block', fontSize:'var(--text-xs)', lineHeight:1.45, color:'rgba(255,255,255,.86)' }}>{text}</span>
        </span>
      ) : null}
    </span>
  );
};
