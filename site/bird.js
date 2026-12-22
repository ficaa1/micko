// Mićko on the wordmark's cursor: flies in, looks around, follows the
// pointer and kisses his reflection when clicked.
(async () => {
  const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
  const mark = document.querySelector('.mark'), blk = mark.querySelector('.blk');
  const canvas = Object.assign(document.createElement('canvas'), { className: 'bird' });
  canvas.setAttribute('aria-hidden', 'true');
  mark.append(canvas);
  const ctx = canvas.getContext('2d');
  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v)), rand = (lo, hi) => lo + Math.random() * (hi - lo);
  const pickOf = (a) => a[Math.floor(Math.random() * a.length)];

  // Render pixels around the block's top centre; the block is 400 by 680 of them, or .5em by .85em.
  const VIEW = [-700, -800, 1400, 1490], EM = 800, FPS = 30;
  const sheets = await (await fetch('img/bird/sheets.json')).json(), images = {};
  const loads = {};
  const load = (name) => (loads[name] ??= (async () => {
    const im = new Image();
    im.src = `img/bird/${name}.webp`;
    await im.decode();
    images[name] = im;
  })());
  let k = 1;
  const size = () => {
    k = (parseFloat(getComputedStyle(mark).fontSize) / EM) * devicePixelRatio;
    canvas.width = Math.round(VIEW[2] * k);
    canvas.height = Math.round(VIEW[3] * k);
    drawn = '';
  };
  let drawn = '';
  const tile = (name, i, a = 1, dx = 0, dy = 0) => {
    const s = sheets[name], im = images[name];
    if (!im) return false;
    const [x, y, w, h] = s.box;
    ctx.globalAlpha = a;
    ctx.drawImage(im, (i % s.cols) * s.w, Math.floor(i / s.cols) * s.h, s.w, s.h, x + dx, y + dy, w, h);
    return true;
  };
  const cel = (name, i, flip) => {
    const [sx, sy, sw, sh, x, y, w, h] = sheets[name].frames[i];
    ctx.save();
    if (flip) ctx.scale(1, -1);
    ctx.drawImage(images[name], sx, sy, sw, sh, x, y, w, h);
    ctx.restore();
  };
  // Clears and draws only when what would be drawn has changed.
  const paint = (key, fn, breath = 0, seated = true) => {
    if (key === drawn) return;
    drawn = key;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.globalCompositeOperation = 'source-over';
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.setTransform(k * (1 - breath * 0.4), 0, 0, k * (1 + breath), -VIEW[0] * k, -VIEW[1] * k);
    fn();
    if (!seated) return;
    // Closes the hairline between his tail and the block's own top edge.
    ctx.globalAlpha = 1;
    ctx.globalCompositeOperation = 'destination-over';
    ctx.fillStyle = '#ca1b1d';
    ctx.fillRect(-199, -1.5, 398, 3);
  };

  // His head: a position on the grid of rendered directions, 57 across and 5
  // down, counted in steps of 6 degrees across. Quick turns go from one to the next. Only his slow drift, always sideways,
  // blends between two of them.
  const MID = 14, LEVEL = 2, SLOW = 800, head = { y: MID, p: LEVEL }, moves = [];
  const soft = (u) => 1 - (1 - u) ** 2.6 * (1 + 1.6 * u);
  const turn = (y, p, ms, wait = 0) => moves.push({ y: clamp(Math.round(y * 2) / 2, 0, 28), p: clamp(Math.round(p), 0, 4), ms, wait });
  const step = (now) => {
    const m = moves[0];
    if (!m) return;
    m.t0 ??= now + m.wait;
    m.from ??= { ...head };
    if (now < m.t0) return;
    // Up and down only has five positions, so he always passes between them quickly.
    const t = now - m.t0, rows = Math.abs(m.p - m.from.p);
    const u = clamp(t / m.ms, 0, 1), v = clamp((t - m.ms * 0.12) / (rows * 55 + 1), 0, 1);
    head.y = m.from.y + (m.y - m.from.y) * soft(u);
    head.p = m.from.p + (m.p - m.from.p) * v;
    if (u === 1 && v === 1) { Object.assign(head, { y: m.y, p: m.p }); moves.shift(); }
  };
  let lids = 0;
  const drawHead = (now) => {
    const breath = 0.006 * (0.5 - 0.5 * Math.cos((now / 1400) * Math.PI)), b = Math.round(breath * 1000) / 1000;
    const row = Math.round(head.p), look = images['look' + row] ? 'look' + row : 'look2';
    if (lids && images.blink) return paint(`b${lids}${Math.round(head.y)},${b}`, () => tile('blink', Math.round(head.y) + (lids === 2 ? 29 : 0)), b);
    const slow = moves[0]?.ms >= SLOW, at = head.y * 2, y = slow ? Math.floor(at) : Math.round(at);
    const mix = slow ? clamp((at - y - 0.2) / 0.6, 0, 1) : 0;
    paint(`h${y},${mix.toFixed(2)},${row},${b}`, () => {
      ctx.globalCompositeOperation = 'lighter';
      if (mix < 1) tile(look, y, 1 - mix);
      if (mix) tile(look, y + 1, mix);
    }, b);
  };

  // Where he looks: at the pointer while it moves, otherwise wherever he likes.
  let pointer = null, pointerAt = -1e9, lookAt = 0, blinkAt = 0, blinkT = 0;
  const aim = () => {
    const r = blk.getBoundingClientRect(), s = r.width / 400;
    const dx = pointer[0] - (r.left + r.width / 2), dy = pointer[1] - (r.top - 310 * s), far = 420 * s;
    return [MID + (Math.atan2(dx, far + Math.abs(dy) * 0.35) * 180) / Math.PI / 6, LEVEL + (Math.atan2(dy, far + Math.abs(dx) * 0.5) * 180) / Math.PI / 14];
  };
  const think = (now) => {
    if (blinkT) {
      const t = now - blinkT;
      lids = t < 40 ? 1 : t < 130 ? 2 : t < 175 ? 1 : 0;
      if (t >= 175) { blinkT = 0; blinkAt = now + rand(1800, 5200); }
      return;
    }
    if (moves.length) return;
    if (now > blinkAt) {
      if (Math.round(head.p) !== LEVEL) turn(head.y, LEVEL, 160);
      else if (images.blink) blinkT = now;
      blinkAt = now + 400;
      return;
    }
    if (now < lookAt) return;
    if (pointer && now - pointerAt < 4500) {
      const [y, p] = aim(), dy = y - head.y, dp = p - head.p;
      if (Math.abs(dy) < 0.9 && Math.abs(dp) < 0.8) return;
      const big = Math.hypot(dy, dp * 2);
      // Big turns come in one swing or two uneven steps; small ones are flicks.
      if (big > 9 && Math.random() < 0.4) { turn(head.y + dy * 0.65, head.p + dp * 0.5, 190); turn(y, p, 330, 60); }
      else turn(y, p, big > 5 ? Math.min(260 + big * 16, SLOW - 100) : 150);
      lookAt = now + rand(60, 260);
      return;
    }
    if (Math.random() < 0.45) turn(head.y + pickOf([-0.5, 0.5, -1, 1, -1.5, 1.5]), head.p, rand(SLOW, 1500));
    else {
      const y = pickOf([MID, MID, MID - 1, 6, 9, 20, 23, 3, 26]) + Math.round(rand(-1, 1)), p = pickOf([2, 2, 2, 1, 3, 3]);
      if (Math.random() < 0.35) { turn(head.y + (y - head.y) * 0.6, p, 170); turn(y, p, 380, 90); } else turn(y, p, rand(300, 560));
    }
    lookAt = now + rand(700, 2600);
  };

  // Clips: he flies in from the upper left, and he kisses his reflection when
  // clicked. Both end in the pose the head starts from.
  const flyIn = (t0) => {
    const { frames, path } = sheets.arrive, r = blk.getBoundingClientRect(), s = r.width / 400;
    const far = Math.max(1, (r.top / s + 60) / -path[0][1]);
    return (now) => {
      const t = ((now - t0) / 1000) * FPS, i = Math.floor(t);
      if (i >= frames.length) return false;
      const a = path[Math.min(i, path.length - 1)], b = path[Math.min(i + 1, path.length - 1)], f = t - i;
      canvas.style.transform = `translate(${(a[0] + (b[0] - a[0]) * f) * far * s}px,${(a[1] + (b[1] - a[1]) * f) * far * s}px)`;
      paint('a' + i, () => cel('arrive', i), 0, i >= path.length);
      return true;
    };
  };
  const kiss = (t0) => {
    const { frames, mirror } = sheets.kiss;
    return (now) => {
      const i = Math.floor(((now - t0) / 1000) * FPS);
      if (i >= frames.length) return false;
      const a = clamp(Math.min((i - mirror[0]) / 8, (mirror[1] - i) / 8), 0, 1);
      paint('k' + i, () => {
        if (a) {
          ctx.save();
          ctx.beginPath();
          ctx.rect(-200, 0, 400, 680);
          ctx.clip();
          ctx.globalAlpha = 0.62 * a;
          cel('kiss', i, true);
          const g = ctx.createLinearGradient(0, 60, 0, 420);
          g.addColorStop(0, 'transparent');
          g.addColorStop(1, '#000');
          ctx.globalAlpha = 1;
          ctx.globalCompositeOperation = 'destination-out';
          ctx.fillStyle = g;
          ctx.fillRect(-200, 0, 400, 680);
          ctx.restore();
        }
        ctx.globalAlpha = 1;
        cel('kiss', i);
      });
      return true;
    };
  };
  let clip = null, asked = false, seen = false, raf = 0;
  const frame = (now) => {
    raf = requestAnimationFrame(frame);
    if (clip) { if (clip(now)) return; clip = null; drawn = ''; canvas.style.transform = ''; lookAt = now + 500; blinkAt = now + 900; }
    if (asked && !moves.length && !blinkT) {
      if (head.y !== MID || head.p !== LEVEL) turn(MID, LEVEL, 240);
      else { asked = false; clip = kiss(now); return; }
    }
    step(now);
    if (!asked || blinkT) think(now);
    drawHead(now);
  };
  const run = (on) => { cancelAnimationFrame(raf); if (on) raf = requestAnimationFrame(frame); };

  new ResizeObserver(() => { size(); if (still || !seen) drawHead(0); }).observe(mark);
  await Promise.all([load('look2'), still || load('arrive')]);
  size();
  if (still) return drawHead(0);

  const wait = mark.getAnimations({ subtree: true }).map((a) => a.finished);
  addEventListener('pointermove', (e) => { if (e.pointerType === 'mouse') { pointer = [e.clientX, e.clientY]; pointerAt = performance.now(); } }, { passive: true });
  await Promise.allSettled(wait);
  let here = false;
  new IntersectionObserver(([e]) => {
    seen = e.isIntersecting;
    if (seen && !here) { here = true; clip = flyIn(performance.now()); }
    run(seen);
  }).observe(mark);
  for (const el of [blk, mark.querySelector('.perch')]) {
    el.addEventListener('pointerenter', () => load('kiss'));
    el.addEventListener('click', () => { load('kiss').then(() => { if (!clip) asked = true; }); });
  }
  // Up and down follows the pointer, so it only loads where there is one.
  await Promise.all((matchMedia('(hover: hover)').matches ? ['blink', 'look1', 'look3', 'look0', 'look4'] : ['blink']).map(load));
})();
