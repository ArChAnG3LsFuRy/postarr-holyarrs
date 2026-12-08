// Everything this page shows is already inside it (window.DATA). To do
// anything else it opens another page, which the plugin builds on the spot.
(function () {
  'use strict';
  var D = window.DATA || { view: 'list', error: 'Postarr did not send this page properly.' };
  var app = document.getElementById('app');

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function go(page) {
    document.body.classList.add('busy');
    location.replace(page);
  }
  function tabs(items, current, pick) {
    var box = el('div', 'tabs');
    items.forEach(function (it) {
      var b = el('button', it[0] === current ? 'on' : '', it[1]);
      b.onclick = function () { pick(it[0]); };
      box.appendChild(b);
    });
    return box;
  }

  // Which tab and search were showing is kept in the address, after the #,
  // so coming back from a title lands in the same place.
  function state() {
    var p = new URLSearchParams(location.hash.slice(1));
    return { kind: p.get('kind') === 'show' ? 'show' : 'movie', q: p.get('q') || '' };
  }
  function hash(s) {
    var p = new URLSearchParams();
    p.set('kind', s.kind);
    if (s.q) p.set('q', s.q);
    return '#' + p.toString();
  }

  function list() {
    var s = state(), titles = D.titles || [];
    var head = el('header');
    head.appendChild(el('h1', '', 'Postarr'));
    var grid = el('main', 'list');
    var msg = el('p', 'note');
    var search = el('input');
    search.type = 'search';
    search.placeholder = 'Search titles';
    search.value = s.q;
    function draw() {
      var q = s.q.trim().toLowerCase();
      grid.textContent = '';
      var rows = titles.filter(function (t) {
        return (s.kind === 'movie' ? t.kind === 'movie' : t.kind !== 'movie') && (!q || t.name.toLowerCase().indexOf(q) >= 0);
      }).sort(function (a, b) { return a.name.localeCompare(b.name); });
      rows.forEach(function (t) {
        var b = el('button', 'row');
        b.append(el('span', '', t.name), el('small', '', t.year || ''));
        b.onclick = function () { go('pick~' + t.id + '~poster.html' + hash(s)); };
        grid.appendChild(b);
      });
      msg.hidden = rows.length > 0;
      msg.textContent = titles.length ? 'Nothing matches.' : 'Your HolyArrs library is empty.';
    }
    var tabBox;
    function setKind(k) {
      s.kind = k;
      history.replaceState(null, '', hash(s));
      var fresh = tabs([['movie', 'Movies'], ['show', 'Shows']], s.kind, setKind);
      tabBox.replaceWith(fresh);
      tabBox = fresh;
      draw();
    }
    tabBox = tabs([['movie', 'Movies'], ['show', 'Shows']], s.kind, setKind);
    search.oninput = function () { s.q = search.value; history.replaceState(null, '', hash(s)); draw(); };
    var badgeBtn = el('button', 'plain', 'Badges');
    badgeBtn.onclick = function () { go('badges.html' + hash(s)); };
    var autoBtn = el('button', 'plain', 'Automatic');
    autoBtn.onclick = function () { go('auto.html' + hash(s)); };
    var collBtn = el('button', 'plain', 'Collections');
    collBtn.onclick = function () { go('clist.html' + hash(s)); };
    head.append(tabBox, search, collBtn, autoBtn, badgeBtn);
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    else if (!D.has_key) app.appendChild(el('p', 'note bad', 'Add your TMDB API key in the plugin\'s settings (Plugins → Postarr → Settings), then open this page again.'));
    app.append(msg, grid);
    draw();
  }

  function pick() {
    var t = D.title || {}, back = 'index.html' + location.hash;
    var head = el('header');
    var b = el('button', 'plain', '← Back');
    b.onclick = function () { go(back); };
    head.append(b, el('h2', '', (t.name || 'Title') + (t.year ? ' (' + t.year + ')' : '')));
    var isSeason = D.season != null;
    var seasonName = D.season === 0 ? 'Specials' : 'Season ' + D.season;
    var kinds = [['poster', 'Posters'], ['backdrop', 'Backgrounds']];
    if (isSeason) kinds.push([D.art, seasonName]);
    head.appendChild(tabs(kinds, D.art, function (a) {
      if (a !== D.art) go('pick~' + t.id + '~' + a + '.html' + location.hash);
    }));
    if ((D.seasons || []).length) {
      var sel = el('select');
      var first = el('option', '', 'Season posters…');
      first.value = '';
      sel.appendChild(first);
      D.seasons.forEach(function (n) {
        var o = el('option', '', n === 0 ? 'Specials' : 'Season ' + n);
        o.value = 's' + n;
        if (o.value === D.art) o.selected = true;
        sel.appendChild(o);
      });
      sel.onchange = function () { if (sel.value && sel.value !== D.art) go('pick~' + t.id + '~' + sel.value + '.html' + location.hash); };
      head.appendChild(sel);
    }
    if (D.art === 'poster') {
      var tl = el('label', 'switch small');
      var tb = el('input');
      tb.type = 'checkbox';
      tb.checked = !!D.textless;
      tb.onchange = function () { go('textless~' + (tb.checked ? 1 : 0) + '~' + t.id + '.html' + location.hash); };
      tl.append(tb, el('span', '', 'No title on poster first'));
      head.appendChild(tl);
    }
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (D.saved && isSeason) app.appendChild(el('p', 'note good', 'Saved. Plex now uses this poster for ' + seasonName + ' of ' + (t.name || 'this show') + '.'));
    else if (D.saved) app.appendChild(el('p', 'note good', 'Saved. HolyArrs now uses this ' + (D.art === 'backdrop' ? 'background' : 'poster') + ' for ' + (t.name || 'this title') + '.'));
    if (isSeason && !D.error) app.appendChild(el('p', 'note', 'Season posters are sent to Plex. HolyArrs itself has no season posters.'));
    if (isSeason && D.auto_on && D.current) {
      var sh = el('p', 'note');
      sh.textContent = D.by_hand ? 'You picked this season poster by hand, so automatic mode leaves it alone. ' : "Automatic mode picks this season's poster. Pick one yourself to keep it. ";
      if (D.by_hand) {
        var srel = el('button', 'plain', 'Let Postarr choose');
        srel.onclick = function () { go('release~' + t.id + '~' + D.art + '.html' + location.hash); };
        sh.appendChild(srel);
      }
      app.appendChild(sh);
    }
    if (D.art === 'poster' && D.auto_on) {
      var how = el('p', 'note');
      how.textContent = D.by_hand ? 'You picked this poster by hand, so automatic mode leaves it alone. ' : "Automatic mode picks this title's poster. Pick one yourself to keep it. ";
      if (D.by_hand) {
        var rel = el('button', 'plain', 'Let Postarr choose');
        rel.onclick = function () { go('release~' + t.id + '.html' + location.hash); };
        how.appendChild(rel);
      }
      app.appendChild(how);
    }
    var cands = D.candidates || [];
    if (!cands.length && !D.error) app.appendChild(el('p', 'note', 'TMDB has no pictures of this kind for this title.'));
    var box = el('div', 'cands' + (D.art === 'backdrop' ? ' wide' : ''));
    cands.forEach(function (c) {
      var inUse = c.file === D.saved || c.file === D.current;
      var card = el('button', 'cand' + (inUse ? ' saved' : ''));
      if (c.img) {
        var img = el('img');
        img.alt = '';
        img.src = c.img;
        card.appendChild(img);
      } else card.textContent = 'Preview not ready';
      card.appendChild(el('span', 'tag', (inUse ? 'In use · ' : '') + c.source + (c.lang ? ' · ' + c.lang.toUpperCase() : (D.art !== 'backdrop' ? ' · No title' : '')) + (c.w ? ' · ' + c.w + '×' + c.h : '')));
      card.onclick = function () {
        card.appendChild(el('span', 'state', 'Saving…'));
        go('apply~' + t.id + '~' + D.art + '~' + c.file + '.html' + location.hash);
      };
      box.appendChild(card);
    });
    app.appendChild(box);
    var nav = el('header');
    nav.style.marginTop = '16px';
    if (D.from > 0) {
      var first = el('button', 'plain', '← First pictures');
      first.onclick = function () { go('pick~' + t.id + '~' + D.art + '.html' + location.hash); };
      nav.appendChild(first);
    }
    if (D.next) {
      var more = el('button', 'plain', 'More pictures →');
      more.onclick = function () { go('pick~' + t.id + '~' + D.art + '~' + D.next + '.html' + location.hash); };
      nav.appendChild(more);
    }
    if (nav.children.length) app.appendChild(nav);
  }

  function clist() {
    var head = el('header');
    var b = el('button', 'plain', '← Back');
    b.onclick = function () { go('index.html' + location.hash); };
    head.append(b, el('h2', '', 'Collections'));
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (!D.plex_on) {
      app.appendChild(el('p', 'note', 'Collections live in Plex. Add your Plex address and token in the plugin\u2019s settings to pick posters for them.'));
      return;
    }
    var rows = D.collections || [];
    if (!rows.length && !D.error) app.appendChild(el('p', 'note', 'Plex has no collections yet.'));
    var grid = el('main', 'list');
    rows.forEach(function (c) {
      var r = el('button', 'row');
      r.append(el('span', '', c.name), el('small', '', c.count ? c.count + ' titles' : ''));
      r.onclick = function () { go('cpick~' + c.key + '~poster.html' + location.hash); };
      grid.appendChild(r);
    });
    app.appendChild(grid);
  }

  function cpick() {
    var head = el('header');
    var b = el('button', 'plain', '← Back');
    b.onclick = function () { go('clist.html' + location.hash); };
    head.append(b, el('h2', '', D.name || 'Collection'));
    head.appendChild(tabs([['poster', 'Posters'], ['backdrop', 'Backgrounds']], D.art, function (a) {
      if (a !== D.art) go('cpick~' + D.key + '~' + a + '.html' + location.hash);
    }));
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (D.saved && !D.current) app.appendChild(el('p', 'note good', 'Saved. Plex now uses this ' + (D.art === 'backdrop' ? 'background' : 'poster') + ' for ' + (D.name || 'this collection') + '.'));
    if (D.none) app.appendChild(el('p', 'note', 'This collection is not a film series TMDB knows (its movies do not share one), so there are no ready-made pictures for it.'));
    var cands = D.candidates || [];
    if (!cands.length && !D.error && !D.none) app.appendChild(el('p', 'note', 'TMDB has no pictures of this kind for this collection.'));
    var box = el('div', 'cands' + (D.art === 'backdrop' ? ' wide' : ''));
    cands.forEach(function (c) {
      var inUse = c.file === D.saved || c.file === D.current;
      var card = el('button', 'cand' + (inUse ? ' saved' : ''));
      if (c.img) {
        var img = el('img');
        img.alt = '';
        img.src = c.img;
        card.appendChild(img);
      } else card.textContent = 'Preview not ready';
      card.appendChild(el('span', 'tag', (inUse ? 'In use · ' : '') + c.source + (c.lang ? ' · ' + c.lang.toUpperCase() : (D.art === 'poster' ? ' · No title' : '')) + (c.w ? ' · ' + c.w + '×' + c.h : '')));
      card.onclick = function () {
        card.appendChild(el('span', 'state', 'Saving…'));
        go('capply~' + D.key + '~' + D.art + '~' + c.file + '.html' + location.hash);
      };
      box.appendChild(card);
    });
    app.appendChild(box);
    var nav = el('header');
    nav.style.marginTop = '16px';
    if (D.from > 0) {
      var first = el('button', 'plain', '← First pictures');
      first.onclick = function () { go('cpick~' + D.key + '~' + D.art + '.html' + location.hash); };
      nav.appendChild(first);
    }
    if (D.next) {
      var more = el('button', 'plain', 'More pictures →');
      more.onclick = function () { go('cpick~' + D.key + '~' + D.art + '~' + D.next + '.html' + location.hash); };
      nav.appendChild(more);
    }
    if (nav.children.length) app.appendChild(nav);
  }

  function wait() {
    app.appendChild(el('p', 'center', 'Saving your picture…'));
    setTimeout(function () { location.replace(D.next + location.hash); }, 300);
  }

  // The badge page: switch badges on, drag them where you want them, save.
  function badges() {
    var L = JSON.parse(JSON.stringify(D.layout)), info = {}, names = (D.badges || []).map(function (b) { info[b.name] = b; return b.name; });
    var head = el('header');
    var back = el('button', 'plain', '← Back');
    back.onclick = function () { go('index.html' + location.hash); };
    head.append(back, el('h2', '', 'Badges'));
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (D.saved) app.appendChild(el('p', 'note good', 'Saved. Posters already in place are being drawn again with this layout; see Automatic for how it is going.'));
    app.appendChild(el('p', 'note', 'Turn badges on, then drag them on the poster. A badge only appears on a title when HolyArrs has a file for it and knows its quality.'));

    var wrap = el('div', 'editor');
    var side = el('div', 'side two');
    var stage = el('div', 'stage');
    if (D.poster) stage.style.backgroundImage = 'url(' + D.poster + ')';
    var boxes = {}, scale = (D.size || 100) / 100;

    function place(n) {
      var b = boxes[n], c = L[n], W = stage.clientWidth, H = stage.clientHeight;
      b.hidden = !c.on;
      if (!c.on) return;
      if (info[n].ribbon) {
        // A corner ribbon: no box, sized by the poster's width, held by its middle.
        var rw = W * D.ribbon * scale;
        b.style.height = 'auto';
        b.style.padding = '0';
        b.style.background = 'none';
        if (b.pic) { b.pic.style.width = rw + 'px'; b.pic.style.height = 'auto'; }
        var rh = b.offsetHeight;
        b.style.left = Math.min(Math.max(c.x * W - rw / 2, 0), Math.max(0, W - rw)) + 'px';
        b.style.top = Math.min(Math.max(c.y * H - rh / 2, 0), Math.max(0, H - rh)) + 'px';
        return;
      }
      var fontPx = Math.max(H / 1500 * D.font * scale, 8);
      var boxH = Math.max(H * D.box * scale, 14, fontPx * 1.55);
      b.style.height = boxH + 'px';
      b.style.borderRadius = Math.max(boxH * 0.22, 4) + 'px';
      b.style.padding = '0 ' + (boxH * 0.18) + 'px';
      var pic = b.pic, words = b.words;
      if (pic) pic.style.height = (boxH * info[n].inside) + 'px';
      if (words) {
        words.style.fontSize = fontPx + 'px';
        // Words alone sit evenly in the box; beside a picture they follow it.
        words.style.margin = pic ? '0 ' + (boxH * D.tail) + 'px 0 ' + (boxH * D.gap) + 'px' : '0 ' + (boxH * 0.09) + 'px';
      }
      var bw = b.offsetWidth, cx = c.x * W;
      var x = c.x > 0.55 ? cx - bw : c.x >= 0.45 ? cx - bw / 2 : cx;
      x = Math.min(Math.max(x, 0), Math.max(0, W - bw));
      var y = Math.min(Math.max(c.y * H - boxH / 2, 0), H - boxH);
      b.style.left = x + 'px';
      b.style.top = y + 'px';
    }
    function placeAll() { names.forEach(place); }

    names.forEach(function (n) {
      var row = el('label', 'switch');
      var box = el('input');
      box.type = 'checkbox';
      box.checked = !!L[n].on;
      box.onchange = function () { L[n].on = box.checked; place(n); };
      var words = el('span', '', info[n].label);
      if (info[n].hint) words.appendChild(el('small', '', info[n].hint));
      row.append(box, words);
      side.appendChild(row);

      var b = el('div', 'badge');
      b.style.background = 'rgba(0,0,0,' + (D.opacity / 100) + ')';
      if (info[n].img) {
        var img = el('img');
        img.alt = info[n].label;
        img.draggable = false;
        img.src = info[n].img;
        img.onload = function () { place(n); };
        b.appendChild(img);
        b.pic = img;
      }
      if (info[n].text) {
        b.words = el('span', '', info[n].text);
        b.appendChild(b.words);
      }
      boxes[n] = b;
      stage.appendChild(b);

      var start = null;
      b.onpointerdown = function (e) {
        b.setPointerCapture(e.pointerId);
        start = { px: e.clientX, py: e.clientY, left: b.offsetLeft, top: b.offsetTop };
        e.preventDefault();
      };
      b.onpointermove = function (e) {
        if (!start) return;
        var W = stage.clientWidth, H = stage.clientHeight, bw = b.offsetWidth, bh = b.offsetHeight;
        var left = Math.min(Math.max(start.left + e.clientX - start.px, 0), W - bw);
        var top = Math.min(Math.max(start.top + e.clientY - start.py, 0), H - bh);
        // The same rule the plugin draws by: a badge on the left keeps its left
        // edge, one on the right its right edge, one in the middle its centre.
        var mid = (left + bw / 2) / W;
        L[n].x = info[n].ribbon ? mid : mid < 0.45 ? left / W : mid > 0.55 ? (left + bw) / W : mid;
        L[n].y = (top + bh / 2) / H;
        b.style.left = left + 'px';
        b.style.top = top + 'px';
      };
      b.onpointerup = b.onpointercancel = function () { start = null; place(n); };
    });

    // How dark the box behind each badge is. The badge picture itself stays solid.
    var opRow = el('label', 'slider');
    var opVal = el('strong', '', D.opacity + '%');
    var opTop = el('span', '', 'Badge background opacity ');
    opTop.appendChild(opVal);
    var op = el('input');
    op.type = 'range';
    op.min = 0;
    op.max = 100;
    op.step = 5;
    op.value = D.opacity;
    function shade() {
      opVal.textContent = op.value + '%';
      L.opacity = parseInt(op.value, 10);
      names.forEach(function (n) { if (!info[n].ribbon) boxes[n].style.background = 'rgba(0,0,0,' + (op.value / 100) + ')'; });
    }
    op.oninput = shade;
    opRow.append(opTop, op);
    side.appendChild(opRow);

    // How big the badges are, against the usual size.
    var szRow = el('label', 'slider');
    var szVal = el('strong', '', (D.size || 100) + '%');
    var szTop = el('span', '', 'Badge size ');
    szTop.appendChild(szVal);
    var sz = el('input');
    sz.type = 'range';
    sz.min = 50;
    sz.max = 200;
    sz.step = 5;
    sz.value = D.size || 100;
    function resize() {
      szVal.textContent = sz.value + '%';
      L.size = parseInt(sz.value, 10);
      scale = L.size / 100;
      placeAll();
    }
    sz.oninput = resize;
    szRow.append(szTop, sz);
    side.appendChild(szRow);

    var save = el('button', 'plain primary', 'Save layout');
    save.onclick = function () {
      names.forEach(function (n) { L[n].x = Math.round(L[n].x * 1000) / 1000; L[n].y = Math.round(L[n].y * 1000) / 1000; });
      var code = btoa(JSON.stringify(L)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
      go('layout~' + code + '.html' + location.hash);
    };
    var reset = el('button', 'plain', 'Back to defaults');
    reset.onclick = function () {
      L = JSON.parse(JSON.stringify(D.defaults));
      Array.prototype.forEach.call(side.querySelectorAll('input[type=checkbox]'), function (i, k) { i.checked = !!L[names[k]].on; });
      op.value = 78;
      shade();
      sz.value = 100;
      resize();
      placeAll();
    };
    side.append(save, reset);

    var left = el('div', 'col');
    left.append(el('h3', '', 'Drag the badges'), stage);
    wrap.append(side, left);
    app.appendChild(wrap);
    if (!D.poster) app.appendChild(el('p', 'note', 'Add a title and a TMDB key to see a real poster behind the badges.'));
    placeAll();
    window.addEventListener('resize', placeAll);
  }

  // Automatic mode: on or off, how the last run went, and a button to run now.
  function auto() {
    var r = D.run || {};
    var head = el('header');
    var back = el('button', 'plain', '← Back');
    back.onclick = function () { go('index.html' + location.hash); };
    head.append(back, el('h2', '', 'Automatic'));
    app.appendChild(head);
    if (!D.has_key) app.appendChild(el('p', 'note bad', "Add your TMDB API key in the plugin's settings first."));
    app.appendChild(el('p', 'note', D.on
      ? 'Automatic mode is on. Every movie and show gets the best poster' + (D.textless ? ' without a title on it' : '') + ', with your badges. New titles and better files are picked up on their own, and the whole library is checked every ' + (D.every || 30) + ' minutes. Posters you pick by hand are kept.'
      : 'Automatic mode is off. Only the posters you pick yourself are set. Turn it on and Postarr gives every movie and show the best poster' + (D.textless ? ' without a title on it' : '') + ', with your badges, and keeps them up to date.'));

    var box = el('div', 'side wide');
    var onL = el('label', 'switch');
    var onB = el('input');
    onB.type = 'checkbox';
    onB.checked = !!D.on;
    onB.onchange = function () { go('auto~' + (onB.checked ? 'on' : 'off') + '.html' + location.hash); };
    var onT = el('span', '', 'Automatic mode: ');
    var onS = el('strong', '', D.on ? 'ON' : 'OFF');
    onS.style.color = D.on ? '#5fd38a' : '#e0a35a';
    onT.appendChild(onS);
    onL.append(onB, onT);
    box.appendChild(onL);
    var now = el('button', 'plain', r.running ? 'Checking…' : 'Check the library now');
    now.disabled = !!r.running;
    now.onclick = function () { go('auto~run.html' + location.hash); };
    box.appendChild(now);
    app.appendChild(box);

    var tl = el('label', 'switch');
    var tb = el('input');
    tb.type = 'checkbox';
    tb.checked = !!D.textless;
    tb.onchange = function () { go('auto~' + (tb.checked ? 'notitles' : 'titles') + '.html' + location.hash); };
    tl.append(tb, el('span', '', 'Prefer posters with no title on them'));
    tl.style.marginBottom = '8px';
    app.appendChild(tl);
    var sl = el('label', 'switch');
    var sb = el('input');
    sb.type = 'checkbox';
    sb.checked = !!D.season_textless;
    sb.onchange = function () { go('auto~' + (sb.checked ? 'seasonnotitles' : 'seasontitles') + '.html' + location.hash); };
    sl.append(sb, el('span', '', 'Prefer season posters with no title on them too (off keeps the season name on each one)'));
    sl.style.marginBottom = '14px';
    app.appendChild(sl);

    var lines = [];
    if (r.running) lines.push('Working: ' + (r.done || 0) + ' of ' + (r.total || 0) + ' titles checked, ' + (r.changed || 0) + ' posters changed so far.');
    else if (r.total) lines.push('Last check: ' + r.total + ' titles, ' + (r.changed || 0) + ' posters changed' + (r.failed ? ', ' + r.failed + ' could not be done' : '') + '.');
    else lines.push('No check has run since the plugin started.');
    lines.push(D.auto + ' poster' + (D.auto === 1 ? '' : 's') + ' picked automatically, ' + D.hand + ' picked by hand.');
    lines.forEach(function (l) { app.appendChild(el('p', 'note', l)); });
    app.appendChild(el('h3', '', 'Plex'));
    if (D.plex_problem) app.appendChild(el('p', 'note bad', 'Plex: ' + D.plex_problem));
    else if (!D.plex_on) app.appendChild(el('p', 'note', 'Plex is not set up. To send posters and season posters to Plex as well, add your Plex address and token in the plugin’s settings (Plugins → Postarr → Settings), and add the same address under “Also allow your own server”.'));
    else if (D.plex_tested) app.appendChild(el('p', 'note good', 'Plex answered. It has ' + D.plex_titles + ' movies and shows' + (D.plex_all != null ? ', and ' + D.plex_found + ' of your ' + D.plex_all + ' HolyArrs titles were found there' : '') + '. Nothing was changed.'));
    else app.appendChild(el('p', 'note good', 'Plex is connected: ' + D.plex_titles + ' movies and shows found there. Posters go to Plex too, and with automatic mode on each season gets its own poster.'));
    (D.sources || []).forEach(function (s) {
      app.appendChild(el('p', 'note' + (s.ok ? ' good' : s.set ? ' bad' : ''), s.name + ': ' + (s.ok ? 'working.' : s.set ? s.note : 'no key set, so it is not used.')));
    });
    var test = el('button', 'plain', 'Test Plex and the picture sources');
    test.style.marginBottom = '14px';
    test.onclick = function () { go('auto~plex.html' + location.hash); };
    app.appendChild(test);
    if (r.last) app.appendChild(el('p', 'note bad', 'Latest problem: ' + r.last));
    if (r.running) setTimeout(function () { location.replace('auto.html' + location.hash); }, 3000);
  }

  ({ list: list, pick: pick, wait: wait, badges: badges, auto: auto, clist: clist, cpick: cpick }[D.view] || list)();
})();
