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
    var acBtn = el('button', 'plain', 'Auto collections');
    acBtn.onclick = function () { go('acoll.html' + hash(s)); };
    var collBtn = el('button', 'plain', 'Collections');
    collBtn.onclick = function () { go('clist.html' + hash(s)); };
    head.append(tabBox, search, collBtn, acBtn, autoBtn, badgeBtn);
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    else if (!D.has_key) app.appendChild(el('p', 'note bad', 'Add your TMDB API key in the plugin\'s settings (System → Add-ons → Postarr → Settings), then open this page again.'));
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
    var isVersion = D.plex_version != null;
    head.appendChild(tabs(kinds, isVersion ? 'poster' : D.art, function (a) {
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
    // Plex only: a title in Plex more than once (an HD and a 4K library) can
    // have a poster for each version there.
    var versionName = '';
    (D.plex_versions || []).forEach(function (v) { if (v.art === D.art) versionName = v.label; });
    if ((D.plex_versions || []).length) {
      var vrow = el('div', 'note');
      var vl = el('label', '', 'Plex version: ');
      var vsel = el('select');
      D.plex_versions.forEach(function (v) {
        var o = el('option', '', v.label + (v.own ? ' (own poster)' : ''));
        o.value = v.art;
        if (v.art === D.art) o.selected = true;
        vsel.appendChild(o);
      });
      vsel.onchange = function () { if (vsel.value !== D.art) go('pick~' + t.id + '~' + vsel.value + '.html' + location.hash); };
      vl.appendChild(vsel);
      vrow.appendChild(vl);
      vrow.appendChild(el('span', '', isVersion
        ? ' For Plex only: this poster goes to the ' + versionName + ' version in Plex. HolyArrs, Emby and Jellyfin keep the poster for all versions.'
        : ' For Plex only: this title is in more than one Plex library, and each version there can have a poster of its own. HolyArrs, Emby and Jellyfin always show the poster for all versions.'));
      if (isVersion && D.own) {
        var same = el('button', 'plain', 'Same as the others');
        same.onclick = function () { same.disabled = true; go('same~' + t.id + '~' + D.plex_version + '.html' + location.hash); };
        vrow.appendChild(same);
      }
      app.appendChild(vrow);
    }
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (D.reset && isVersion) app.appendChild(el('p', 'note good', 'Done. The ' + versionName + ' version in Plex has the poster for all versions again.'));
    else if (D.saved && isVersion) app.appendChild(el('p', 'note good', 'Saved. Plex now uses this poster for the ' + versionName + ' version of ' + (t.name || 'this title') + ' only.'));
    else if (D.saved && isSeason) app.appendChild(el('p', 'note good', 'Saved. Your media server now uses this poster for ' + seasonName + ' of ' + (t.name || 'this show') + '.'));
    else if (D.saved) app.appendChild(el('p', 'note good', 'Saved. HolyArrs now uses this ' + (D.art === 'backdrop' ? 'background' : 'poster') + ' for ' + (t.name || 'this title') + '.'));
    if (D.saved && D.missed) app.appendChild(el('p', 'note bad', D.missed));
    if (isSeason && !D.error) app.appendChild(el('p', 'note', 'Season posters are sent to your media server (Plex, Emby or Jellyfin). HolyArrs itself has no season posters.'));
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
    if (isVersion && !D.own && D.current && !D.error) app.appendChild(el('p', 'note', 'This version has the poster for all versions (marked In use). Pick another to give it one of its own.'));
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
    var ac = el('button', 'plain', 'Auto collections');
    ac.onclick = function () { go('acoll.html' + location.hash); };
    head.append(b, el('h2', '', 'Collections'), ac);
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

  function acoll() {
    var job = D.job || {}, sets = D.sets || [], lists = (D.lists || []).slice(), refused = (D.refused || []).slice();
    var head = el('header');
    var b = el('button', 'plain', '← Back');
    b.onclick = function () { go('index.html' + location.hash); };
    head.append(b, el('h2', '', 'Auto collections'));
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    if (!D.plex_on) {
      app.appendChild(el('p', 'note', 'Automatic collections are made in Plex. Add your Plex address and token in the plugin’s settings first.'));
      return;
    }
    function card(title, blurb) {
      var c = el('section', 'accard');
      c.appendChild(el('h3', '', title));
      if (blurb) c.appendChild(el('p', 'hint', blurb));
      app.appendChild(c);
      return c;
    }
    function tick(text, small, on) {
      var l = el('label', 'actick');
      var box = el('input');
      box.type = 'checkbox';
      box.checked = !!on;
      var w = el('span', '', text);
      if (small) w.appendChild(el('small', '', small));
      l.append(box, w);
      l.box = box;
      return l;
    }

    // The top card: what this is, and the three buttons.
    var top = card('Collections built for you on Plex', 'Tick the sets you want and press Save choices, then Preview changes to see exactly what would be made, updated or deleted. Nothing you choose here changes Plex until you press Apply to Plex. Postarr only ever changes or deletes collections it made itself (' + (D.managed || 0) + ' so far); a collection of your own with the same name is left alone.');
    var keepL = tick('Keep them up to date after every library scan (charts change, new titles arrive)', '', D.keep);
    var keep = keepL.box;
    top.appendChild(keepL);
    var boxes = {}, mins = {};
    var bar = el('div', 'acbar');
    var save = el('button', 'plain', 'Save choices');
    save.onclick = function () {
      // What is still in the boxes counts too, and so does what was turned down
      // before: it is then named again rather than lost.
      if (!addTyped()) return;
      var all = lists.concat(refused.map(function (l) { return { name: l.name, ref: l.ref }; }));
      var s = sets.map(function (x) { return (boxes[x.key].checked ? '1' : '0') + '.' + (parseInt(mins[x.key].value, 10) || x.min); }).join('_');
      var code = all.length ? btoa(unescape(encodeURIComponent(JSON.stringify(all)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '') : '';
      go('acsave~' + s + '~' + (keep.checked ? '1' : '0') + '~x' + code + '.html' + location.hash);
    };
    var prev = el('button', 'plain', 'Preview changes');
    prev.onclick = function () { go('acrun~preview.html' + location.hash); };
    var rows = job.rows || [], n = { create: 0, update: 0, 'delete': 0, same: 0, skip: 0, kept: 0, failed: 0 };
    rows.forEach(function (r) { n[r.do] = (n[r.do] || 0) + 1; });
    var apply = el('button', 'plain primary', 'Apply to Plex');
    apply.onclick = function () { go('acrun~apply.html' + location.hash); };
    // Plex is only changed after a preview has shown what would happen.
    apply.disabled = !!job.running || !job.at || !!job.apply || !!job.err;
    if (apply.disabled && !job.running) apply.title = 'Preview changes first';
    prev.disabled = save.disabled = !!job.running;
    bar.append(save, prev, apply);
    top.appendChild(bar);
    var unsaved = el('p', 'note', 'Not saved yet: press Save choices, then Preview changes.');
    unsaved.hidden = true;
    top.appendChild(unsaved);
    // A preview is of the saved choices, so it waits until these are.
    function changed() {
      unsaved.hidden = false;
      prev.disabled = apply.disabled = true;
      prev.title = apply.title = 'Save your choices first';
    }
    var old = D.keep && D.pending ? ' Until then your collections are not kept up to date either.' : '';
    if (D.saved) top.appendChild(el('p', 'note good', (D.error ? 'The rest is saved.' : 'Saved.') + (D.pending ? ' Nothing in Plex has changed yet: use Preview changes, then Apply to Plex.' + old : '')));
    else if (old && !job.running) top.appendChild(el('p', 'note', 'Your new choices are saved but not in Plex yet: use Preview changes, then Apply to Plex.' + old));
    if (job.running) {
      var pct = job.total ? ' (' + job.done + ' of ' + job.total + ')' : '';
      top.appendChild(el('p', 'note good', (job.apply ? 'Updating Plex: ' : 'Preview: ') + (job.phase || 'working') + pct + '…'));
      // A new name each time, or the browser treats it as the same page and fetches nothing.
      setTimeout(function () { location.replace('acoll~r' + Date.now() + '.html' + location.hash); }, 3000);
    }
    if (job.err) top.appendChild(el('p', 'note bad', 'It stopped: ' + job.err));
    (job.notes || []).forEach(function (t) { top.appendChild(el('p', 'note bad', t)); });
    if (job.at && !job.running) {
      var did = job.apply;
      top.appendChild(el('p', 'note' + (!did ? '' : job.err || n.failed ? ' bad' : ' good'), (did ? 'Done at ' : 'Preview at ') + new Date(job.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) + ': ' +
        n.create + (did ? ' made, ' : ' to make, ') + n.update + (did ? ' updated, ' : ' to update, ') + n['delete'] + (did ? ' deleted, ' : ' to delete, ') +
        n.same + ' already right, ' + n.skip + ' skipped' + (n.failed ? ', ' + n.failed + ' failed' : '') + (n.kept ? ', ' + n.kept + ' kept' : '') + '.' +
        (did || job.err ? '' : ' Press Apply to Plex to do it.')));
      var words = { create: did ? 'made' : 'new', update: did ? 'updated' : 'update', same: 'no change', skip: 'skipped', 'delete': did ? 'deleted' : 'delete', kept: 'kept', failed: 'failed' };
      var out = el('div', 'acrows');
      rows.forEach(function (r) {
        if (r.do === 'same' && rows.length > 60) return;
        var line = el('div', 'row');
        var t = el('span', '', r.name);
        t.title = r.set + (r.note ? ': ' + r.note : '');
        var bits = [r.kind === 'show' ? 'shows' : 'movies', words[r.do] || r.do];
        if (r.do === 'update') bits.push('+' + (r.add || 0) + ' −' + (r.remove || 0));
        else if (r.count) bits.push(r.count + ' titles');
        if (r.note) bits.push(r.note);
        line.append(t, el('small', '', bits.join(' · ')));
        out.appendChild(line);
      });
      top.appendChild(out);
    }

    // Your own collections: community lists being followed.
    var own = card('Your own collections', 'Build a collection from an MDBList or Trakt list: paste its web address and give the collection a name. MDBList lists need the MDBList API key' + (D.has_mdb ? '' : ' (not set)') + '; Trakt lists need the Trakt Client ID' + (D.has_trakt ? '' : ' (not set)') + '. Only titles you have are added.');
    var listBox = el('div', 'aclists');
    function showLists() {
      while (listBox.firstChild) listBox.removeChild(listBox.firstChild);
      if (!lists.length && !refused.length) listBox.appendChild(el('p', 'hint', 'None yet.'));
      lists.forEach(function (l, i) {
        var r = el('div', 'row');
        r.append(el('span', '', l.name), el('small', '', l.ref));
        var x = el('button', 'plain', 'Remove');
        x.onclick = function () { lists.splice(i, 1); changed(); showLists(); };
        r.appendChild(x);
        listBox.appendChild(r);
      });
      refused.forEach(function (l, i) {
        var r = el('div', 'row bad');
        r.append(el('span', '', l.name || '(no name)'), el('small', '', l.ref + (l.why ? ' · not saved: ' + l.why : '')));
        var fix = el('button', 'plain', 'Edit');
        fix.onclick = function () { edit(i); nameIn.focus(); };
        var x = el('button', 'plain', 'Remove');
        x.onclick = function () { refused.splice(i, 1); showLists(); };
        r.append(fix, x);
        listBox.appendChild(r);
      });
    }
    own.appendChild(listBox);
    var add = el('div', 'acadd');
    var nameIn = el('input');
    nameIn.type = 'text';
    nameIn.placeholder = 'Collection name';
    var refIn = el('input');
    refIn.type = 'text';
    refIn.placeholder = 'https://mdblist.com/lists/… or https://trakt.tv/users/…/lists/…';
    var addBtn = el('button', 'plain', '+ Add a collection');
    var half = el('p', 'note bad', 'A collection needs both a name and the address of its list.');
    half.hidden = true;
    // Adds what is in the boxes; false when only one of them is filled in.
    function addTyped() {
      var nm = nameIn.value.trim(), r = refIn.value.trim();
      half.hidden = !nm === !r;
      if (!half.hidden) {
        (nm ? refIn : nameIn).focus();
        return false;
      }
      if (nm) {
        lists.push({ name: nm, ref: r });
        nameIn.value = refIn.value = '';
        changed();
        showLists();
      }
      return true;
    }
    // Puts a list that was turned down back in the boxes; what is in them already takes its place.
    function edit(i) {
      var l = refused[i], was = { name: nameIn.value.trim(), ref: refIn.value.trim() };
      if (was.name || was.ref) refused.splice(i, 1, was); else refused.splice(i, 1);
      nameIn.value = l.name;
      refIn.value = l.ref;
      showLists();
    }
    addBtn.onclick = addTyped;
    nameIn.onkeydown = refIn.onkeydown = function (e) { if (e.key === 'Enter') addTyped(); };
    add.append(nameIn, refIn, addBtn);
    own.append(add, half);
    if (refused.length) edit(0);
    showLists();

    // One card per group of sets, two to a row.
    var needs = { mdblist: 'needs an MDBList API key in the plugin’s settings', omdb: 'needs an OMDb API key in the plugin’s settings' };
    var grid = null, last = '';
    sets.forEach(function (s) {
      if (s.group !== last) {
        grid = el('div', 'acgrid');
        card(s.group, '').appendChild(grid);
        last = s.group;
      }
      var row = el('div', 'acset');
      var l = el('label', 'actick');
      var box = el('input');
      box.type = 'checkbox';
      box.checked = !!s.on;
      boxes[s.key] = box;
      var w = el('span', '', s.name);
      if (s.movies) w.appendChild(el('i', 'chip', 'Movies'));
      if (s.shows) w.appendChild(el('i', 'chip', 'TV'));
      if (s.have) w.appendChild(el('b', 'onplex', s.have + ' on Plex'));
      w.appendChild(el('small', '', s.desc + (s.ready ? '' : ' — ' + (needs[s.needs] || 'needs a key'))));
      l.append(box, w);
      var mn = el('input', 'min');
      mn.type = 'number';
      mn.min = 1;
      mn.max = 500;
      mn.value = s.min;
      mn.title = 'Fewest titles a collection needs before it is made';
      mins[s.key] = mn;
      if (s.one) row.append(l); else row.append(l, mn);
      grid.appendChild(row);
    });
    app.appendChild(el('p', 'hint', 'The number beside a set is the fewest titles a collection needs before it is made. Remember to press Save choices after changing anything.'));
    app.addEventListener('input', changed);
    // The page is opened again every few seconds while Postarr is busy, which would lose anything filled in.
    if (job.running) Array.prototype.forEach.call(app.querySelectorAll('.accard input, .aclists button, .acadd button'), function (x) { x.disabled = true; });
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
    if (r.running) lines.push('Working: ' + (r.done || 0) + ' of ' + (r.total || 0) + ' titles checked, ' + (r.changed || 0) + ' posters changed so far' + (r.failed ? ', ' + r.failed + ' could not be done' : '') + '.' + (r.now ? ' Now on: ' + r.now + '.' : ''));
    else if (r.total) lines.push('Last check: ' + r.total + ' titles, ' + (r.changed || 0) + ' posters changed' + (r.failed ? ', ' + r.failed + ' could not be done' : '') + '.');
    else lines.push('No check has run since the plugin started.');
    lines.push(D.auto + ' poster' + (D.auto === 1 ? '' : 's') + ' picked automatically, ' + D.hand + ' picked by hand.');
    lines.forEach(function (l) { app.appendChild(el('p', 'note', l)); });

    // What the plugin has been doing, newest first. While a check runs the
    // page reloads itself every few seconds, so this follows along.
    var fh = el('div', 'feedhead');
    fh.appendChild(el('h3', '', 'Activity' + (r.running ? ' (live)' : '')));
    var fr = el('button', 'plain', 'Refresh');
    fr.onclick = function () { reload(); };
    fh.appendChild(fr);
    app.appendChild(fh);
    var feed = el('div', 'feed');
    var fl = D.feed || [];
    if (!fl.length) feed.appendChild(el('div', 'feedline dim', 'Nothing yet since the plugin started.'));
    fl.forEach(function (f) {
      var d = new Date(f.at);
      var kind = /could not|problems?\b(?![^,]*\b0 problems)|not understood|failed|error/i.test(f.text) && !/, 0 problems$/.test(f.text) ? ' bad'
        : /put another poster|not noticed|no TMDB API key|no poster found/i.test(f.text) ? ' warn'
        : /\bsaved to\b|\bsent\b/i.test(f.text) ? ' good' : '';
      var row = el('div', 'feedline' + kind);
      row.appendChild(el('time', '', isNaN(d) ? '' : d.toLocaleTimeString()));
      row.appendChild(el('span', '', f.text));
      feed.appendChild(row);
    });
    app.appendChild(feed);
    app.appendChild(el('h3', '', 'Media servers'));
    if (D.plex_problem) app.appendChild(el('p', 'note bad', 'Plex: ' + D.plex_problem));
    else if (!D.plex_on) app.appendChild(el('p', 'note', 'Plex is not set up. To send posters and season posters to Plex as well, add your Plex address and token in the plugin’s settings (System → Add-ons → Postarr → Settings). Then open the plugin’s Choices tab and, under Your choices, type its name and port without http://, such as host.docker.internal:32400, in “Also allow your own server” and select Save.'));
    else if (D.plex_tested) app.appendChild(el('p', 'note good', 'Plex answered. It has ' + D.plex_titles + ' movies and shows' + (D.plex_all != null ? ', and ' + D.plex_found + ' of your ' + D.plex_all + ' HolyArrs titles were found there' : '') + '. Nothing was changed.'));
    else app.appendChild(el('p', 'note good', 'Plex is connected: ' + D.plex_titles + ' movies and shows found there. Posters go to Plex too, and with automatic mode on each season gets its own poster.'));
    (D.servers || []).forEach(function (s) {
      if (s.problem) app.appendChild(el('p', 'note bad', s.name + ': ' + s.problem));
      else if (s.tested) app.appendChild(el('p', 'note good', s.name + ' answered. It has ' + s.titles + ' movies and shows' + (s.all != null ? ', and ' + s.found + ' of your ' + s.all + ' HolyArrs titles were found there' : '') + '. Nothing was changed.'));
      else app.appendChild(el('p', 'note good', s.name + ' is connected: ' + s.titles + ' movies and shows found there. Posters, backgrounds and season posters go to ' + s.name + ' too.'));
    });
    (D.sources || []).forEach(function (s) {
      app.appendChild(el('p', 'note' + (s.ok ? ' good' : s.set ? ' bad' : ''), s.name + ': ' + (s.ok ? 'working.' : s.set ? s.note : 'no key set, so it is not used.')));
    });
    var test = el('button', 'plain', 'Test the media servers and the picture sources');
    test.style.marginBottom = '14px';
    test.onclick = function () { go('auto~plex.html' + location.hash); };
    app.appendChild(test);
    app.appendChild(el('h3', '', 'Coming from the Postarr app?'));
    var imp = el('button', 'plain', 'Import from Postarr');
    imp.style.marginBottom = '14px';
    imp.onclick = function () { go('import.html' + location.hash); };
    app.appendChild(imp);
    if (r.last) app.appendChild(el('p', 'note bad', 'Latest problem: ' + r.last));
    // Reload under a new name each time: opening the very address the page is
    // already on, # part included, only jumps within it and fetches nothing.
    // The scroll position rides along after the #.
    function reload() {
      var p = new URLSearchParams(location.hash.slice(1));
      p.set('y', String(Math.round(window.scrollY || 0)));
      location.replace('auto~r' + Date.now() + '.html#' + p.toString());
    }
    var y = parseInt(new URLSearchParams(location.hash.slice(1)).get('y'), 10);
    if (y > 0 && /auto~r\d+\.html$/.test(location.pathname)) window.scrollTo(0, y);
    if (r.running) setTimeout(reload, 3000);
  }

  function importer() {
    var p = D.plan || {};
    var head = el('header');
    var b = el('button', 'plain', '← Back');
    b.onclick = function () { go('auto.html' + location.hash); };
    head.append(b, el('h2', '', 'Import from Postarr'));
    app.appendChild(head);
    if (D.error) app.appendChild(el('p', 'note bad', D.error));
    function card(title, blurb) {
      var c = el('section', 'accard');
      c.appendChild(el('h3', '', title));
      if (blurb) c.appendChild(el('p', 'hint', blurb));
      app.appendChild(c);
      return c;
    }
    function names(c, n, list, what) {
      if (!n) return;
      var more = n > list.length ? ' and ' + (n - list.length) + ' more' : '';
      c.appendChild(el('p', 'hint', n + ' ' + what + ': ' + list.join(', ') + more + '.'));
    }
    if (D.missing) {
      var how = card('Bring your setup over from the Postarr app', 'If you already use the Postarr app with Plex, this carries on from where you are instead of starting again: the posters, backdrops and season posters you chose, your badges, and your auto collections.');
      var ol = el('ol', 'steps');
      ol.appendChild(el('li', '', 'In the Postarr app, open Settings, go to Backup and press Export for HolyArrs. It saves a file called postarr-export.json, with no keys or passwords in it.'));
      ol.appendChild(el('li', '', 'Copy that file into this plugin’s data folder on the machine HolyArrs runs on: ' + (D.folder || 'plugins/postarr/data inside HolyArrs’ config folder') + ' (that is plugins/postarr/data inside HolyArrs’ config folder).'));
      ol.appendChild(el('li', '', 'Come back to this page. It shows what would be brought over before anything is imported.'));
      how.appendChild(ol);
      var again = el('button', 'plain', 'Look again');
      again.onclick = function () { go('import.html' + location.hash); };
      how.appendChild(again);
      return;
    }
    if (!D.plan) return;
    var when = p.made ? new Date(p.made) : null;
    var top = card(D.done ? 'Imported' : 'Ready to import', 'From ' + p.file + (when && !isNaN(when) ? ', made ' + when.toLocaleString() : '') + (p.app ? ' by Postarr ' + p.app : '') + '. It lists ' + (p.in_file || 0) + ' titles.');
    if (D.done) {
      top.appendChild(el('p', 'note good', 'Done. This was only written down in the plugin: nothing has been sent to HolyArrs or Plex.'));
    } else {
      top.appendChild(el('p', 'hint', 'Importing only writes these choices down in the plugin, so it treats them as already made. Nothing is sent to HolyArrs or Plex by the import itself, and nothing in the Postarr app changes.'));
    }
    function tick(text, small, on) {
      var l = el('label', 'actick');
      var box = el('input');
      box.type = 'checkbox';
      box.checked = on;
      box.disabled = !!D.done;
      var w = el('span', '', text);
      w.appendChild(el('small', '', small));
      l.append(box, w);
      l.box = box;
      var row = el('div', 'acset');
      row.appendChild(l);
      top.appendChild(row);
      return box;
    }
    var art = tick('Artwork: ' + (p.posters || 0) + ' posters, ' + (p.backdrops || 0) + ' backdrops, ' + (p.seasons || 0) + ' season posters, ' + (p.collart || 0) + ' collection posters',
      'Kept as picked by hand, so automatic mode leaves them alone. Plex already has them, so Plex’s copies are not sent again; they are only redrawn later if the badges on a title change.' +
      (p.already ? ' ' + p.already + ' titles already have a poster you picked here and are left as they are.' : '') +
      (p.notapplied ? ' ' + p.notapplied + ' posters were only suggested in the app and never sent to Plex, so they are not brought over.' : ''), true);
    var bad = tick('Badges: ' + (p.badges_on || 0) + ' switched on, with their size and opacity',
      'Replaces the badge settings here: the same badges switched on, in the same places. The few badge styles the app has and this plugin does not (logo colours, flag shape) are not brought over.', true);
    var col = tick('Auto collections: ' + (p.sets || 0) + ' sets switched on, ' + (p.lists || 0) + ' followed lists, ' + (p.managed || 0) + ' collections in Plex taken over',
      'Taking a collection over means this plugin may update or delete it, as the app could. Nothing happens to them until you open Auto collections, press Preview changes and then Apply to Plex. “Keep them up to date” is left off.' +
      (p.foreign ? ' ' + p.foreign + ' collections the app made are of a kind this plugin does not make; they stay untouched.' : ''), true);
    names(top, p.nomatch_n, p.nomatch || [], 'titles are not in HolyArrs’ library and are skipped');
    names(top, (p.nolist || []).length, p.nolist || [], 'followed lists can’t be brought over; their collections in Plex stay untouched');
    names(top, p.nofetch_n, p.nofetch || [], 'posters came from somewhere this plugin cannot fetch again (uploaded, taken from Plex, or made by the app), so those titles are left exactly as they are');
    var bar = el('div', 'acbar');
    if (D.done) {
      var send = el('button', 'plain primary', 'Send the posters to HolyArrs now');
      send.title = 'Draws each imported poster with its badges and gives it to HolyArrs. Plex is left as it is.';
      send.onclick = function () { go('auto~run.html' + location.hash); };
      var ac = el('button', 'plain', 'Open Auto collections');
      ac.onclick = function () { go('acoll.html' + location.hash); };
      var bd = el('button', 'plain', 'Check the badges');
      bd.onclick = function () { go('badges.html' + location.hash); };
      bar.append(send, bd, ac);
      top.appendChild(bar);
      top.appendChild(el('p', 'hint', 'Sending to HolyArrs takes a while for a big library; the Automatic page shows how far it has got. Once you are happy, stop the Postarr app’s own scans so the two do not undo each other.'));
    } else {
      var run = el('button', 'plain primary', 'Import');
      run.onclick = function () {
        go('imprun~' + (art.checked ? '1' : '0') + (bad.checked ? '1' : '0') + (col.checked ? '1' : '0') + '.html' + location.hash);
      };
      bar.appendChild(run);
      top.appendChild(bar);
    }
  }

  // Opened from a title's More menu in HolyArrs: the title is in this page's
  // own address (?title_id=123&kind=movie), which the plugin never sees, so
  // the page reads it and opens that title's picker. Without one it shows
  // the library, as HolyArrs asks of such a page.
  function choose() {
    var q = new URLSearchParams(location.search);
    var id = q.get('title_id') || '', kind = q.get('kind') === 'show' ? 'show' : 'movie';
    app.appendChild(el('p', 'hint', 'Opening the posters for this title…'));
    if (/^[1-9]\d{0,14}$/.test(id)) go('pick~' + id + '~poster.html#kind=' + kind);
    else go('index.html');
  }

  ({ list: list, choose: choose, pick: pick, wait: wait, badges: badges, auto: auto, clist: clist, cpick: cpick, acoll: acoll, 'import': importer }[D.view] || list)();
})();
