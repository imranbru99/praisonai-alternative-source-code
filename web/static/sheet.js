(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  // the editor: line numbers, and an answer from the checker while somebody types
  const ed = $('#text');
  if (ed) {
    const nums = $('#nums'), finds = $('#finds'), what = $('#what'), send = async format => {
      const f = new URLSearchParams({ text: ed.value, sheet: ed.dataset.sheet || 0 }); if (format) f.set('format', '1');
      const r = await fetch('/app/sheets/check', { method: 'POST', body: f }); return r.ok ? r.json() : null;
    };
    let bad = new Set(), turn = 0, timer;
    const lines = () => { const n = ed.value.split('\n').length; nums.replaceChildren(...Array.from({ length: n }, (_, i) => { const s = document.createElement('span'); s.textContent = i + 1 + '\n'; if (bad.has(i + 1)) s.className = 'bad'; return s; })); nums.scrollTop = ed.scrollTop; };
    const jump = (l, c) => { const ls = ed.value.split('\n'); let at = 0; for (let i = 0; i < l - 1 && i < ls.length; i++) at += ls[i].length + 1; at += [...(ls[l - 1] || '')].slice(0, c - 1).join('').length; ed.focus(); ed.setSelectionRange(at, at); ed.scrollTop = Math.max(0, l * 21 - ed.clientHeight / 2); };
    const show = d => {
      if (!d) return; finds.replaceChildren(); bad = new Set(d.findings.filter(f => f.level === 'error').map(f => f.line));
      for (const f of d.findings) { const li = document.createElement('li'); if (f.level === 'hint') li.className = 'hint'; const b = document.createElement('button'); b.type = 'button'; b.textContent = `Line ${f.line}, column ${f.column}`; b.onclick = () => jump(f.line, f.column); li.append(b, ' ' + f.message + ' ' + (f.fix || '')); finds.append(li); }
      if (!bad.size) { const li = document.createElement('li'); li.className = 'ok'; li.textContent = 'No mistakes.' + (d.tidy ? '' : ' “Tidy up” would bring it into its one form.'); finds.prepend(li); }
      what.replaceChildren();
      if (d.changes) {
        const p = document.createElement('p'); p.textContent = d.most === '$0.00' ? 'A run costs nothing.' : `A run can cost ${d.most} at most.`; what.append(p);
        const wide = d.changes.some(c => c.kind === 'wider'), h = document.createElement('p'); h.className = 'note'; h.textContent = !d.changes.length ? 'The same as the version in force.' : wide ? 'This may do more than the version in force. It will wait for an approval.' : 'This may not do more than the version in force. It will count at once.'; what.append(h);
        const ul = document.createElement('ul'); ul.className = 'changes'; for (const c of d.changes) { const li = document.createElement('li'); li.className = c.kind; li.textContent = c.text; ul.append(li); } what.append(ul);
      }
      lines();
    };
    const soon = () => { lines(); clearTimeout(timer); timer = setTimeout(async () => { const t = ++turn, d = await send(); if (t === turn) show(d); }, 350); };
    ed.addEventListener('input', soon); ed.addEventListener('scroll', () => { nums.scrollTop = ed.scrollTop; });
    ed.addEventListener('keydown', e => { if (e.key !== 'Enter' || e.isComposing) return; const at = ed.selectionStart, l = ed.value.slice(0, at).split('\n').at(-1), pad = l.match(/^ */)[0] + (/:\s*[|>]?-?\s*$/.test(l) ? '  ' : ''); if (pad) { e.preventDefault(); ed.setRangeText('\n' + pad, at, ed.selectionEnd, 'end'); soon(); } });
    $('#tidy').onclick = async () => { const d = await send(true); if (d && d.text) { ed.value = d.text; } show(d); };
    let clean = ed.value; ed.form.addEventListener('submit', () => { clean = ed.value; }); addEventListener('beforeunload', e => { if (ed.value !== clean) e.preventDefault(); });
    soon();
  }
  // the page of a run: a task and its lines light up together, and news come in by themselves
  const page = $('#take');
  const light = on => { const s = on.closest('[data-task]'); $$('.lit').forEach(x => x.classList.remove('lit')); if (s) $$('.src li').filter(x => x.dataset.of === s.dataset.task).forEach(x => x.classList.add('lit')); };
  if (page) {
    page.addEventListener('mouseover', e => light(e.target)); page.addEventListener('focusin', e => light(e.target));
    let again = false, busy = false;
    const news = async () => {
      if (busy) { again = true; return; } busy = true;
      try {
        const r = await fetch(location.pathname); if (r.ok) {
          const d = new DOMParser().parseFromString(await r.text(), 'text/html'), n = $('#take', d), open = $$('details[open]', page).map(x => x.id), tops = $$('.scroll', page).map(x => x.scrollTop);
          if (n) { page.innerHTML = n.innerHTML; open.forEach(i => { const x = i && document.getElementById(i); if (x) x.open = true; }); $$('.scroll', page).forEach((x, i) => { x.scrollTop = tops[i] || 0; }); }
        }
      } finally { busy = false; if (again) { again = false; setTimeout(news, 300); } }
    };
    if (window.live) window.live.addEventListener('take', e => { if (JSON.parse(e.data).id === +page.dataset.id) news(); });
    if (page.dataset.over !== 'true') { const t = setInterval(() => { news(); if ($('#over', page)) clearInterval(t); }, 5000); }
  }
  $$('[data-pick]').forEach(s => s.onchange = () => { location.href = s.value; });
})();
