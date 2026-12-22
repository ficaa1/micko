// Steps through a failed run, previews the skins and plays Mićko's film.
(() => {
  const { CW, LH, draw, add, view } = Term;
  const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
  const narrow = matchMedia('(max-width: 860px)');
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));
  const rand = (lo, hi) => lo + Math.random() * (hi - lo);

  // Calls fn(true) when el scrolls into view and fn(false) when it leaves.
  const watch = (el, fn, opts) => new IntersectionObserver((es) => fn(es[es.length - 1].isIntersecting), opts).observe(el);

  // On wide windows one terminal stays put while the steps scroll past it. It
  // shows the screen of the step nearest the middle; each step names its own.
  const stage = $('.stage'), items = $$('.steps li');
  const QUERY = 20;
  const steps = items.map((li) => ({ li, data: $('.shot', li).dataset, term: add(stage), was: '' }));
  const place = (s) => {
    const w = stage.clientWidth, h = stage.clientHeight, { key, name, scale, opts } = view(s.data, w);
    if (s.was !== key) draw(s.term, name, opts);
    s.was = key;
    const k = Math.min(scale, (h - 48) / s.term.offsetHeight);
    s.term.style.transform = `translateY(${(h - s.term.offsetHeight * k) / 2}px) scale(${k})`;
  };
  new ResizeObserver(() => {
    if (!stage.clientWidth) return;
    clearTimeout(typing);
    steps.forEach((s) => { s.was = ''; place(s); });
  }).observe(stage);

  let on = null, typing = 0;
  const type = (s, i = 0) => {
    if (i > QUERY) return place(s);
    draw(s.term, 'typing_' + String(i).padStart(2, '0'));
    s.was = '';
    typing = setTimeout(type, i === 0 || i === QUERY ? 600 : rand(45, 95), s, i + 1);
  };
  const pick = () => {
    if (!stage.clientWidth) return;
    const mid = innerHeight / 2;
    const off = ({ li }) => { const b = li.getBoundingClientRect(); return Math.abs((b.top + b.bottom) / 2 - mid); };
    const next = steps.reduce((a, b) => (off(b) < off(a) ? b : a));
    if (next === on) return;
    on = next;
    clearTimeout(typing);
    for (const s of steps) [s.li, s.term].forEach((el) => el.classList.toggle('on', s === on));
    if (on === steps[0] && stage.clientWidth >= 640 && !still) type(on);
  };
  watch(stage, (seen) => {
    if (seen) { addEventListener('scroll', pick, { passive: true }); pick(); } else {
      removeEventListener('scroll', pick);
      clearTimeout(typing);
      on = null;
    }
  });
  new ResizeObserver(pick).observe(document.body);

  // Skins: each term shows its own slice until one is picked.
  const strip = $('.strip'), names = $('.names');
  const skins = Object.keys(SCREENS).filter((n) => n.startsWith('skin_')).map((n) => n.slice(5))
    .sort((a, b) => b.startsWith('micko') - a.startsWith('micko'));
  let slices = [], pinned = -1;
  const wear = (i) => {
    slices.forEach((t, j) => t.classList.toggle('on', i === j));
    buttons.forEach((b, j) => b.classList.toggle('on', i === j));
  };
  const pin = (i) => {
    pinned = pinned === i ? -1 : i;
    buttons.forEach((b, j) => b.setAttribute('aria-pressed', j === pinned));
    wear(pinned);
  };
  const buttons = skins.map((name, i) => {
    const b = document.createElement('button');
    b.innerHTML = `<i style="background:linear-gradient(90deg,${SKINS[name].bg} 50%,${SKINS[name].accent} 0)"></i>${name}`;
    b.setAttribute('aria-pressed', false);
    b.addEventListener('pointerenter', (e) => e.pointerType === 'mouse' && wear(i));
    b.addEventListener('pointerleave', () => wear(pinned));
    b.addEventListener('click', () => pin(i));
    names.append(b);
    return b;
  });
  const slice = (e) => clamp(Math.floor((e.clientX / strip.clientWidth) * skins.length), 0, skins.length - 1);
  strip.addEventListener('pointermove', (e) => e.pointerType === 'mouse' && wear(slice(e)));
  strip.addEventListener('pointerleave', () => wear(pinned));
  strip.addEventListener('click', (e) => pin(slice(e)));
  const dress = () => {
    const w = (narrow.matches ? 65 : 124) * CW, k = strip.clientWidth / w;
    strip.style.height = 13 * LH * k + 'px';
    slices.forEach((t) => { t.style.width = w + 'px'; t.style.transform = `scale(${k})`; });
  };
  new ResizeObserver(dress).observe(strip);
  watch(strip, (near) => {
    if (!near || slices.length) return;
    slices = skins.map((name, i) => {
      const t = add(strip);
      draw(t, 'skin_' + name, { parts: [[0, 3, 16]] });
      t.style.setProperty('--l', (i / skins.length) * 100 + '%');
      t.style.setProperty('--r', (1 - (i + 1) / skins.length) * 100 + '%');
      return t;
    });
    dress();
    wear(pinned);
  }, { rootMargin: '100% 0px' });

  // Mićko in the app: his captured routine, 46 columns of the pane around him.
  const roost = $('.roost'), perch = add(roost), EDGE = 0.5;
  new ResizeObserver(() => {
    const k = roost.clientWidth / (46 * CW);
    perch.style.transform = `translate(${-60 * CW * k}px,${EDGE * roost.clientHeight - 3.5 * LH * k}px) scale(${k})`;
  }).observe(roost);
  let was = '', t0 = 0, raf = 0;
  const routine = (now) => {
    const t = ((now - t0) / 1000) % 40;
    const name = SEQS.perch.reduce((n, [at, f]) => (at <= t ? f : n), 'perch_000');
    if (name !== was) draw(perch, (was = name), { parts: [[0, 1, 20]] });
    raf = requestAnimationFrame(routine);
  };
  draw(perch, 'perch_000', { parts: [[0, 1, 20]] });
  if (!still) watch(roost, (seen) => { cancelAnimationFrame(raf); if (seen) { t0 = performance.now(); raf = requestAnimationFrame(routine); } });

  // Mićko in 3D: plays once when he scrolls into view, unless you paused him
  // or asked for less motion.
  const reel = $('.reel video'), reelButton = $('.reel button');
  let held = still;
  const label = () => { reelButton.textContent = reel.ended ? 'Play again' : reel.paused ? 'Play' : 'Pause'; };
  const play = () => reel.play().catch(() => {});
  reel.controls = false;
  reelButton.hidden = false;
  ['play', 'pause', 'ended'].forEach((e) => reel.addEventListener(e, label));
  reelButton.addEventListener('click', () => { held = !reel.paused; if (held) reel.pause(); else play(); });
  label();
  if (!still) {
    reel.poster = 'media/micko-3d-start.jpg';
    watch(reel, (near) => { if (near) reel.preload = 'auto'; }, { rootMargin: '100% 0px' });
    watch(reel, (seen) => { if (!seen) reel.pause(); else if (!held && !reel.ended) play(); }, { threshold: 0.6 });
  }

  // The tour: opened by a click, so it plays with sound.
  const film = $('.film'), video = $('video', film);
  $('[data-film]').addEventListener('click', () => {
    video.poster = video.dataset.poster;
    film.showModal();
    video.play().catch(() => {});
  });
  film.addEventListener('close', () => video.pause());
  film.addEventListener('click', (e) => e.target === film && film.close());
})();
