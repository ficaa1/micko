// Draws the captured screens in screens.js as text, in 9 × 20 px cells.
window.Term = (() => {
  const CW = 9, LH = 20;
  const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);

  // Block elements are drawn as cell backgrounds, so bars have no seams.
  const cut = (dir, pct) => `linear-gradient(${dir},currentColor ${pct}%,transparent ${pct}%)`;
  const shade = (pct) => `color-mix(in srgb,currentColor ${pct}%,transparent)`;
  const BLOCKS = { '█': 'currentColor', '▀': cut('180deg', 50), '▄': cut('0deg', 50), '▐': cut('270deg', 50), '▕': cut('270deg', 12.5),
    '▔': cut('180deg', 12.5), '▁': cut('0deg', 12.5), '░': shade(28), '▒': shade(50), '▓': shade(75) };
  ['▏', '▎', '▍', '▌', '▋', '▊', '▉'].forEach((ch, i) => (BLOCKS[ch] = cut('90deg', (i + 1) * 12.5)));

  const rowHTML = (row, text) => row.map(([chars, fg, bg, fl]) => {
    let st = `color:${fg || text};`;
    if (bg) st += `background:${bg};`;
    if (fl & 1) st += 'font-weight:700;';
    if (fl & 2) st += 'opacity:.6;';
    if (fl & 8) st += 'text-decoration:underline;';
    let inner = '';
    for (const ch of chars) {
      const c = ch.codePointAt(0);
      if (c < 128) inner += esc(ch);
      else if (BLOCKS[ch]) inner += `<i class="${'░▒▓'.includes(ch) ? 'k s' : 'k'}" style="background:${BLOCKS[ch]}"></i>`;
      else if (c >= 0x2500 && c <= 0x257f) inner += ch;
      else inner += `<i>${ch}</i>`;
    }
    return `<span${bg ? ' class="b"' : ''} style="${st}">${inner}</span>`;
  }).join('');

  // A row without its first n characters.
  const after = (row, n) => row.flatMap(([chars, ...style]) => {
    const kept = [...chars].slice(n);
    n = Math.max(n - [...chars].length, 0);
    return kept.length ? [[kept.join(''), ...style]] : [];
  });

  // Draws parts of a screen, each [first column, first row, end row), with a gap
  // between them. By default that is everything below the app's header line.
  // hot is a pattern: rows that match it stay lit and the rest dim.
  const draw = (term, name, { parts = [[0, 1]], hot = '' } = {}) => {
    const { cols, rows, skin } = SCREENS[name], { bg, text } = SKINS[skin];
    term.style.width = (cols - Math.min(...parts.map(([col]) => col))) * CW + 'px';
    term.style.background = bg;
    term.classList.toggle('aim', !!hot);
    const lit = hot && new RegExp(hot);
    term.innerHTML = parts.map(([col, from, to]) => rows.slice(from, to).map((r) =>
      `<div class="r${lit && lit.test(r.map(([s]) => s).join('')) ? ' hot' : ''}">${rowHTML(after(r, col), text)}</div>`).join('')).join('<div class="r"></div>');
  };
  const add = (box) => {
    const t = document.createElement('div');
    t.className = 'term';
    box.append(t);
    return t;
  };

  // What a box w pixels wide shows of a .shot, and at which scale. Below 640px
  // that is data-crop, "SCREEN COLUMN,FROM,TO ...", at a readable size and cut
  // off on the right, or else the narrow capture, NAME_s.
  const view = ({ screen, hot, crop }, w) => {
    const small = w < 640, [cropped, ...at] = (small && crop || '').split(' ');
    const name = cropped || (small && SCREENS[screen + '_s'] ? screen + '_s' : screen);
    const parts = at.length ? at.map((p) => p.split(',').map(Number)) : undefined;
    const fit = w / ((SCREENS[name].cols - Math.min(...(parts || [[0]]).map(([col]) => col))) * CW);
    return { key: name + at, name, scale: Math.min(parts ? Math.max(fit, 0.87) : fit, 1.3), opts: { parts, hot } };
  };
  const shot = (box) => {
    const term = add(box);
    let was = '';
    const place = () => {
      const pad = getComputedStyle(box), w = box.clientWidth - parseFloat(pad.paddingLeft) - parseFloat(pad.paddingRight);
      if (w <= 0) return;
      const { key, name, scale, opts } = view(box.dataset, w);
      if (was !== key) draw(term, name, opts);
      was = key;
      term.style.transform = `scale(${scale})`;
      box.style.height = term.offsetHeight * scale + parseFloat(pad.paddingTop) + parseFloat(pad.paddingBottom) + 'px';
    };
    // Placed at once, so a link to a heading below lands on it.
    place();
    new ResizeObserver(place).observe(box);
  };
  document.querySelectorAll('.shot').forEach(shot);

  return { CW, LH, draw, add, view };
})();
