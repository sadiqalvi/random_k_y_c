// The Branding Studio's preview (Stage 3, Step 3a). It takes a theme only from a
// postMessage whose origin is one of the dashboard origins on <html data-parents> and whose
// source is the frame's own parent, checks every value with the server's rules
// (internal/branding), and sets the custom properties theme.css would. It never writes
// markup from a message: text goes through textContent, colours through
// style.setProperty after a #rrggbb check, fonts through the FontFace API from the
// allowlist on <html data-fonts>.
'use strict';

(function () {
  const root = document.documentElement;
  const parents = (root.dataset.parents || '').split(' ').filter(Boolean);
  let fonts = [];
  try {
    fonts = JSON.parse(root.dataset.fonts || '[]');
  } catch (e) {
    fonts = [];
  }
  const hex = /^#[0-9a-f]{6}$/;
  const sha = /^[0-9a-f]{64}$/;
  const screens = ['intake', 'form', 'verify', 'documents', 'review'];

  // pyPSX's own values (branding.Effective).
  const light = {
    page_background: '#f5f5f3',
    card_surface: '#ffffff',
    card_border: '#e4e3df',
    text_color: '#16150f',
    muted_text: '#55534c',
    button_fill: '#ff5100',
    button_text: '#ffffff',
    button_hover: '#f77e0d',
    input_surface: '#ffffff',
    input_border: '#d2d0ca',
    input_focus: '#ff5100',
    error_accent: '#b42318',
    success_accent: '#2f7d4f',
  };
  const dark = Object.assign({}, light, {
    page_background: '#0f0f0e',
    card_surface: '#181816',
    card_border: '#2a2a26',
    text_color: '#f4f3ef',
    muted_text: '#b9b7ae',
    input_surface: '#1f1f1c',
    input_border: '#3a3a35',
    error_accent: '#f97066',
    success_accent: '#7fc79a',
  });
  const props = {
    page_background: ['--bg'],
    card_surface: ['--surface'],
    card_border: ['--border'],
    text_color: ['--text'],
    muted_text: ['--text-2', '--text-3'],
    button_fill: ['--brand'],
    button_text: ['--brand-ink'],
    button_hover: ['--brand-hover'],
    input_surface: ['--input-bg'],
    input_border: ['--input-border'],
    input_focus: ['--focus'],
    error_accent: ['--bad'],
    success_accent: ['--ok'],
    // PR 2's tokens: written only when set, never from a preset (branding.baseColours).
    secondary_fill: ['--btn2-bg'],
    secondary_border: ['--btn2-border'],
    secondary_text: ['--btn2-ink'],
    input_placeholder: ['--input-placeholder'],
    error_text: ['--err-text'],
    error_background: ['--err-bg'],
    error_border: ['--err-border'],
    selected_border: ['--choice-border'],
    selected_background: ['--choice-bg'],
    secondary_hover: ['--btn2-hover'],
  };
  const noBase = {
    secondary_fill: 1,
    secondary_border: 1,
    secondary_text: 1,
    input_placeholder: 1,
    error_text: 1,
    error_background: 1,
    error_border: 1,
    selected_border: 1,
    selected_background: 1,
    secondary_hover: 1,
  };
  const frames = {
    none: ['0', 'none'],
    line: ['1px', 'none'],
    shadow: ['0', '0 1px 3px rgba(0, 0, 0, 0.08), 0 8px 24px rgba(0, 0, 0, 0.08)'],
  };
  const loaded = {};

  function colour(v) {
    return typeof v === 'string' && hex.test(v.trim().toLowerCase()) ? v.trim().toLowerCase() : '';
  }

  function radius(v) {
    return Number.isInteger(v) && v >= 0 && v <= 24 ? v + 'px' : '';
  }

  function plain(v, max) {
    if (typeof v !== 'string') return '';
    const s = v.trim();
    // printable, one line, no markup characters (branding.plainText)
    if (!s || s.length > max || /[\u0000-\u001f\u007f<>"'`{}\\]/.test(s)) return '';
    return s;
  }

  function reset() {
    root.removeAttribute('style');
  }

  // Each face of an allowlisted font (Poppins has four weights, the others one variable file).
  function setFont(key) {
    const f = fonts.find((x) => x.key === key && x.installed);
    if (!f) return;
    const faces = Array.isArray(f.faces) ? f.faces : [];
    if (!faces.length) {
      root.style.setProperty('--font', "system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif");
      return;
    }
    const apply = () =>
      root.style.setProperty('--font', "'" + f.family + "', system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif");
    if (loaded[f.key]) {
      apply();
      return;
    }
    const file = /^[a-z0-9-]+\.woff2$/;
    const weight = /^[0-9]{3,4}( [0-9]{3,4})?$/;
    const loads = faces
      .filter((x) => file.test(x.file) && weight.test(x.weight))
      .map((x) =>
        new FontFace(f.family, "url('/kyc/hosted/assets/fonts/" + x.file + "') format('woff2')", {
          weight: x.weight,
          display: 'swap',
        })
          .load()
          .then((face) => document.fonts.add(face)),
      );
    Promise.all(loads)
      .then(() => {
        loaded[f.key] = true;
        apply();
      })
      .catch(() => {});
  }

  // branding.Theme.Greys: the shades boxes and borders use (--inset, --border-strong, --ok-bg),
  // from the theme's own colours, so a light theme stays light on a device in dark mode.
  function lum(h) {
    const c = [1, 3, 5]
      .map((i) => parseInt(h.substr(i, 2), 16) / 255)
      .map((v) => (v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)));
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
  }
  function mix(a, b, p) {
    let out = '#';
    for (const i of [1, 3, 5]) {
      const x = parseInt(a.substr(i, 2), 16),
        y = parseInt(b.substr(i, 2), 16);
      out += Math.round(x + (y - x) * p)
        .toString(16)
        .padStart(2, '0');
    }
    return out;
  }
  function greys(theme, preset) {
    let surface = colour(theme.card_surface),
      text = colour(theme.text_color);
    if (!surface && !text) {
      if (preset === 'light') return ['#f0efec', '#d2d0ca', '#e7f3ec'];
      if (preset === 'dark') return ['#1f1f1c', '#3a3a35', '#242b26'];
      return null;
    }
    if (!surface)
      surface =
        preset === 'dark' ? '#181816' : preset === 'light' ? '#ffffff' : lum(text) > 0.4 ? '#181816' : '#ffffff';
    const light = lum(surface) > 0.4;
    if (!text) text = light ? '#16150f' : '#f4f3ef';
    const ok = colour(theme.success_accent) || (light ? '#2f7d4f' : '#7fc79a');
    return [mix(surface, text, 0.06), mix(surface, text, 0.18), mix(surface, ok, 0.12)];
  }

  function apply(theme) {
    reset();
    if (!theme || typeof theme !== 'object') return;
    const preset = theme.preset === 'dark' || theme.preset === 'light' ? theme.preset : '';
    const base = preset === 'dark' ? dark : light;
    if (preset) root.style.setProperty('color-scheme', preset);
    Object.keys(props).forEach((k) => {
      const v = colour(theme[k]) || (preset && !noBase[k] ? base[k] : '');
      if (v) props[k].forEach((p) => root.style.setProperty(p, v));
    });
    const g = greys(theme, preset);
    if (g) {
      root.style.setProperty('--inset', g[0]);
      root.style.setProperty('--border-strong', g[1]);
      root.style.setProperty('--ok-bg', g[2]);
    }
    if (colour(theme.error_background) || colour(theme.error_border)) {
      root.style.setProperty('--err-pad', '10px 12px');
      root.style.setProperty('--err-border-width', '1px');
    }
    const cr = radius(theme.card_radius);
    if (cr) root.style.setProperty('--card-radius', cr);
    const br = radius(theme.button_radius);
    if (br) root.style.setProperty('--btn-radius', br);
    const ir = radius(theme.input_radius);
    if (ir) root.style.setProperty('--input-radius', ir);
    // branding.validWeight: the weights every bundled font carries.
    if ([400, 500, 600, 700].indexOf(theme.button_weight) >= 0)
      root.style.setProperty('--btn-weight', String(theme.button_weight));
    const fr = frames[theme.card_frame];
    if (fr) {
      root.style.setProperty('--card-border-width', fr[0]);
      root.style.setProperty('--card-shadow', fr[1]);
    }
    if (typeof theme.font === 'string') setFont(theme.font);
    const title = plain(theme.page_title, 60);
    document.title = title || 'pyPSX · Branding preview';
    const logo = document.getElementById('brandLogo');
    if (typeof theme.logo === 'string' && sha.test(theme.logo)) {
      logo.src = '/kyc/hosted/assets/logo/' + theme.logo + '.png';
      logo.alt = plain(theme.display_name, 40) || 'Logo';
      logo.hidden = false;
    } else {
      logo.removeAttribute('src');
      logo.hidden = true;
    }
  }

  function show(screen) {
    if (screens.indexOf(screen) < 0) return;
    document.querySelectorAll('[data-screen]').forEach((s) => {
      s.hidden = s.dataset.screen !== screen;
    });
  }

  // Sample screens only: no form is ever sent (form-action 'none' would refuse it anyway).
  document.addEventListener('submit', (ev) => ev.preventDefault());
  // The chosen card, as on the hosted page (a class as well as :has()).
  function markChoices() {
    document.querySelectorAll('.choice').forEach((l) => {
      const i = l.querySelector('input');
      l.classList.toggle('on', !!(i && i.checked));
    });
  }
  document.addEventListener('change', markChoices);
  markChoices();

  window.addEventListener('message', (ev) => {
    if (ev.source !== window.parent || parents.indexOf(ev.origin) < 0) return;
    const d = ev.data;
    if (!d || typeof d !== 'object' || d.type !== 'pypsx-kyc-preview') return;
    if ('theme' in d) apply(d.theme);
    if (typeof d.screen === 'string') show(d.screen);
  });

  // Tell the dashboard the preview is ready for a theme (no data in it).
  if (window.parent !== window) {
    parents.forEach((o) => window.parent.postMessage({ type: 'pypsx-kyc-preview-ready' }, o));
  }
})();
