(function () {
  const kbox = document.getElementById('apikey');
  const key = () => (kbox && kbox.value) || localStorage.getItem('necro-key') || '';
  if (kbox) { kbox.value = localStorage.getItem('necro-key') || ''; kbox.addEventListener('change', () => localStorage.setItem('necro-key', kbox.value)); }
  const hdr = () => { const h = { 'content-type': 'application/json' }; if (key()) h.authorization = 'Bearer ' + key(); return h; };
  const api = (m, u, b) => fetch(u, { method: m, headers: hdr(), body: b ? JSON.stringify(b) : undefined });

  const seance = document.getElementById('seance');
  if (seance) seance.addEventListener('submit', async (e) => {
    e.preventDefault();
    const f = new FormData(seance);
    const body = { url: f.get('url'), name: f.get('name') || undefined, docsUrl: f.get('docsUrl') || undefined, readOnly: !!f.get('readOnly') };
    const box = document.getElementById('ouija'); box.hidden = false; box.textContent = '';
    const line = (cls, t) => { const s = document.createElement('div'); s.className = cls; s.textContent = t; box.appendChild(s); };
    const r = await api('POST', '/api/services', body);
    const j = await r.json();
    if (!r.ok) { line('error', '☠ ' + (j.error || r.status)); return; }
    line('', '🕯️ The spirits stir…');
    const es = new EventSource('/api/services/' + j.slug + '/discovery-log');
    es.onmessage = (m) => { const l = JSON.parse(m.data); line(l.level, '› ' + l.message); };
    es.addEventListener('done', (m) => {
      es.close(); const d = JSON.parse(m.data);
      line(d.status === 'alive' ? '' : 'error', d.status === 'alive' ? '✨ ' + d.tools + ' tools raised from the dead.' : '☠ The ritual failed (' + d.status + ').');
      if (d.status === 'alive') setTimeout(() => { location.href = '/services/' + j.slug; }, 1200);
    });
  });

  const rd = document.getElementById('rediscover');
  if (rd) rd.addEventListener('click', async () => { await api('POST', '/api/services/' + rd.dataset.slug + '/rediscover'); setTimeout(() => location.reload(), 2500); });
  const rm = document.getElementById('remove');
  if (rm) rm.addEventListener('click', async () => { if (confirm('Bury this service?')) { await api('DELETE', '/api/services/' + rm.dataset.slug); location.href = '/'; } });

  // Ritual tester: a form generated from the tool's JSON Schema.
  document.querySelectorAll('details.tool').forEach((d) => {
    const form = d.querySelector('form.ritual'); let schema = {};
    try { schema = JSON.parse(form.dataset.schema); } catch (e) { /* ignore */ }
    const props = schema.properties || {}, req = new Set(schema.required || []);
    Object.keys(props).forEach((k) => {
      const p = props[k], t = Array.isArray(p.type) ? p.type[0] : p.type;
      const lab = document.createElement('label'); lab.textContent = k + (req.has(k) ? ' *' : '') + (p.description ? ' — ' + p.description : '');
      let inp;
      if (p.enum) { inp = document.createElement('select'); if (!req.has(k)) inp.add(new Option('', '')); p.enum.forEach((v) => inp.add(new Option(String(v), String(v)))); }
      else if (t === 'boolean') { inp = document.createElement('select'); inp.add(new Option('', '')); inp.add(new Option('true', 'true')); inp.add(new Option('false', 'false')); }
      else if (t === 'object' || t === 'array' || !t) { inp = document.createElement('textarea'); inp.rows = 2; inp.placeholder = 'JSON'; }
      else { inp = document.createElement('input'); inp.type = (t === 'integer' || t === 'number') ? 'number' : 'text'; if (t === 'number') inp.step = 'any'; }
      inp.name = k; inp.dataset.type = t || 'json'; lab.appendChild(inp); form.appendChild(lab);
    });
    d.querySelector('button.run').addEventListener('click', async () => {
      const args = {};
      form.querySelectorAll('[name]').forEach((i) => {
        if (i.value === '') return;
        const t = i.dataset.type; let v = i.value;
        try {
          if (t === 'integer') v = parseInt(v, 10);
          else if (t === 'number') v = parseFloat(v);
          else if (t === 'boolean') v = v === 'true';
          else if (t === 'object' || t === 'array' || t === 'json') v = JSON.parse(v);
        } catch (e) { v = i.value; }
        args[i.name] = v;
      });
      const r = await api('POST', '/api/tools/' + d.dataset.tool + '/test', { arguments: args });
      const j = await r.json();
      d.querySelector('.out').textContent = (j.isError ? '☠ ' : '✨ ') + (j.status || '') + '\n' + (j.structured ? JSON.stringify(j.structured, null, 2) : j.text || j.error);
      d.querySelector('.rawreq').textContent = (j.raw && j.raw.request) || '';
      d.querySelector('.rawres').textContent = (j.raw && j.raw.response) || '';
    });
  });
})();
