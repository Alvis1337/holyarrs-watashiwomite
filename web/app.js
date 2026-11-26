// Watashiwomite page. HolyArrs 1.3.1 shows it in a sandboxed frame that can
// load no file by address, so the plugin sends the whole page each time with
// its data inside (window.__WM_BOOT), and every action reloads the frame at
// c/<key>/<action>/<args>/<view>.html (see pages.go).
(function () {
  "use strict";
  const BOOT = window.__WM_BOOT || {};
  const KEY = BOOT.key;
  let S = BOOT.state;
  const THUMBS = BOOT.thumbs || {};
  const BASE = location.pathname.split("/").slice(0, 5).join("/") + "/";
  const ui = Object.assign({ tab: "dashboard", filter: "all", list: "all", q: "", detail: null, detailFrom: "dashboard", famOpen: [], removeSel: [],
    fixQ: null, fixKind: null, fixSeason: null, loginUrl: "", link: null, okMsg: "", awaitRemoval: false, openedAt: Date.now(), tries: 0 }, BOOT.view || {});
  ui.famOpen = new Set(ui.famOpen);
  ui.removeSel = new Set(ui.removeSel);
  const LABEL = { watching: "Watching", plan_to_watch: "Plan to watch", completed: "Completed", on_hold: "On hold", dropped: "Dropped" };
  const STATE = { synced: "In Library", added: "Added", pending: "Needs sync", not_found: "Not found", error: "Error", skipped: "Skipped", asked: "Requested", limit: "Limit reached" };
  const TYPE = { tv: "TV", ona: "ONA", ova: "OVA", movie: "Movie", special: "Special", tv_special: "TV special", music: "Music" };
  const $ = (s, el) => (el || document).querySelector(s);

  // ---------- plumbing ----------
  function esc(v) {
    return String(v == null ? "" : v).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }
  function b64url(s) {
    const bytes = new TextEncoder().encode(s);
    let bin = "";
    bytes.forEach((b) => (bin += String.fromCharCode(b)));
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function viewArg() {
    const v = Object.assign({}, ui, { famOpen: [...ui.famOpen], removeSel: [...ui.removeSel] });
    delete v.fixList;
    return b64url(JSON.stringify(v));
  }
  let leaving = false;
  function go(path) {
    if (leaving) return;
    leaving = true;
    document.body.classList.add("busy");
    // If the reload never arrives (a sign-in in front of HolyArrs dropping it,
    // or the page's ten minutes are up), say so instead of staying grey.
    setTimeout(() => {
      leaving = false;
      document.body.classList.remove("busy");
      toast("That didn't reach the plugin. Open Watashiwomite again from the sidebar; if it keeps happening, sign out of the sign-in in front of HolyArrs and back in.", true);
    }, 8000);
    location.replace(BASE + path);
  }
  // act runs one action: the frame reloads with its result.
  function act(name, args, okMsg) {
    ui.okMsg = okMsg || "";
    go(`c/${KEY}/${name}/${args ? b64url(JSON.stringify(args)) : "_"}/${viewArg()}.html`);
  }
  function refresh() {
    ui.okMsg = "";
    go(`v/${viewArg()}.html`);
  }
  function thumb(id, cls) {
    const t = THUMBS[String(id)];
    return t ? `<img loading="lazy" ${cls ? `class="${cls}"` : ""} src="${t}" alt="">` : `<span class="noimg ${cls || ""}" aria-hidden="true"></span>`;
  }
  function toast(msg, bad) {
    const t = document.createElement("div");
    t.className = "toast" + (bad ? " bad" : "");
    t.textContent = msg;
    $("#toasts").appendChild(t);
    setTimeout(() => t.remove(), bad ? 8000 : 3500);
  }
  function ago(t) {
    if (!t || t.startsWith("0001")) return "never";
    const s = (Date.now() - new Date(t).getTime()) / 1000;
    if (s < 0) return "in " + until(t);
    if (s < 60) return "just now";
    if (s < 3600) return Math.floor(s / 60) + " min ago";
    if (s < 172800) return Math.floor(s / 3600) + " h ago";
    return Math.floor(s / 86400) + " days ago";
  }
  function until(t) {
    const s = (new Date(t).getTime() - Date.now()) / 1000;
    if (s <= 60) return "a minute";
    if (s < 3600) return Math.round(s / 60) + " min";
    return Math.round(s / 3600) + " h";
  }
  function hasTime(t) { return !!t && !t.startsWith("0001"); }
  function when(t) { return t && !t.startsWith("0001") ? new Date(t).toLocaleString() : "—"; }

  // ---------- frame ----------
  const TABS = [["dashboard", "Dashboard"], ["sync", "Sync"], ["family", "Family"], ["history", "History"], ["settings", "Settings"]];
  function renderTop() {
    $("#tabs").innerHTML = TABS.map(([id, l]) => `<button role="tab" data-tab="${id}" aria-selected="${ui.tab === id}">${l}</button>`).join("");
    const p = S.progress || {};
    const who = S.mal.user ? `<span class="chip" title="MyAnimeList">● ${esc(S.mal.user)}</span>` : `<span class="chip">Not signed in</span>`;
    $("#topActions").innerHTML = `${who}
      <button class="btn" data-do="preview" ${p.running || !S.mal.user ? "disabled" : ""}>Preview</button>
      <button class="btn primary" data-do="sync" ${p.running ? "disabled" : ""}>${p.running ? "Working…" : "Sync now"}</button>
      <button class="btn" id="refresh" title="Load the latest">↻</button>`;
    const pr = $("#progress");
    if (p.running) {
      const pct = p.of > 0 ? Math.round((p.done / p.of) * 100) : 0;
      pr.hidden = false;
      pr.innerHTML = `<div class="row between"><span>${esc(kindLabel(p.kind))}: ${esc(p.note)}</span><span class="muted">${p.of ? pct + "%" : ""}</span></div>
        <div class="bar ${p.of ? "" : "indet"}"><i style="width:${pct}%"></i></div>`;
    } else if (p.result && Date.now() - new Date(p.started).getTime() < 120000) {
      pr.hidden = false;
      pr.innerHTML = `<span>${esc(kindLabel(p.kind))} finished: ${esc(p.result)}</span>`;
    } else pr.hidden = true;
  }
  function kindLabel(k) { return ({ sync: "Sync", preview: "Preview", search: "Search missing", refresh: "Refresh metadata", remove: "Removing" })[k] || k; }

  function render() {
    if (!S) return;
    renderTop();
    const views = { dashboard: viewDashboard, sync: viewSync, family: viewFamily, history: viewHistory, settings: viewSettings };
    // Keep what someone is typing across the regular refresh.
    const keepFocus = document.activeElement && document.activeElement.id;
    const caret = document.activeElement && document.activeElement.selectionStart;
    const typed = {};
    document.querySelectorAll("#main input[id], #main textarea[id]:not([readonly])").forEach((el) => {
      if (el.type !== "checkbox") typed[el.id] = el.value;
    });
    $("#main").innerHTML = (setupNote() || "") + views[ui.tab]();
    Object.keys(typed).forEach((id) => {
      const el = document.getElementById(id);
      if (el && id !== "q") el.value = typed[id];
    });
    if (keepFocus) {
      const el = document.getElementById(keepFocus);
      if (el) { el.focus(); try { el.setSelectionRange(caret, caret); } catch (_) {} }
    }
    // The detail dialog is drawn only when opened, so a refresh never resets
    // a half-made change in it.
  }

  function setupNote() {
    if (!S.connected) return `<div class="panel note bad">HolyArrs gave the plugin no address. It works only when HolyArrs runs it.</div>`;
    if (!S.mal.configured) return `<div class="panel note warn"><b>Almost there.</b> Make a MyAnimeList API client at <b>myanimelist.net/apiconfig</b>, then put its Client ID in this plugin's settings on the Plugins page. Settings → MyAnimeList account explains each field.</div>`;
    if (!S.mal.user && ui.tab !== "settings") return `<div class="panel note">Sign in to MyAnimeList in <a href="#" data-tab="settings">Settings</a> to sync your own list. Family lists work without it.</div>`;
    return "";
  }

  // ---------- dashboard ----------
  function counts(es) {
    const c = { total: es.length, synced: 0, need: 0, errors: 0 };
    es.forEach((e) => {
      if (e.status === "synced" || e.status === "added") c.synced++;
      else if (e.status === "not_found" || e.status === "pending") c.need++;
      else if (e.status === "error") c.errors++;
    });
    return c;
  }
  function filtered() {
    const q = ui.q.trim().toLowerCase();
    return S.entries.filter((e) => {
      if (ui.list !== "all" && e.mal.status !== ui.list) return false;
      if (ui.filter === "synced" && !(e.status === "synced" || e.status === "added")) return false;
      if (ui.filter === "need" && !(e.status === "not_found" || e.status === "pending")) return false;
      if (ui.filter === "errors" && e.status !== "error") return false;
      if (ui.filter === "attention" && !["not_found", "pending", "error"].includes(e.status)) return false;
      if (q) {
        const names = [e.mal.title, e.mal.en, e.mal.ja, e.title_name, ...(e.mal.synonyms || [])].join(" ").toLowerCase();
        if (!names.includes(q)) return false;
      }
      return true;
    });
  }
  function viewDashboard() {
    const c = counts(S.entries);
    const stat = (id, n, l, cls) => `<button class="stat ${cls} ${ui.filter === id ? "on" : ""}" data-filter="${id}"><b>${n}</b><span>${l}</span></button>`;
    const lists = ["all", ...S.statuses].map((s) => `<button class="pill ${ui.list === s ? "on" : ""}" data-list="${s}">${s === "all" ? "All lists" : LABEL[s]}</button>`).join("");
    const es = filtered();
    let body;
    if (!S.entries.length) {
      body = `<div class="empty"><h3>No sync data yet</h3><p>Go to the Sync tab to run your first sync.</p><button class="btn primary" data-tab="sync">Open Sync</button></div>`;
    } else if (!es.length) {
      body = `<div class="empty">Nothing matches these filters.</div>`;
    } else {
      body = `<div class="grid">${es.map(card).join("")}</div>`;
    }
    return `<div class="hero">
        ${stat("all", c.total, "Total anime", "")}
        ${stat("synced", c.synced, "In the Library", "ok")}
        ${stat("need", c.need, "Need sync", "warn")}
        ${stat("errors", c.errors, "Errors", "bad")}
      </div>
      <div class="toolbar">
        <input type="search" id="q" placeholder="Search anime…" value="${esc(ui.q)}">
        <button class="pill ${ui.filter === "attention" ? "on" : ""}" data-filter="attention">Needs attention</button>
      </div>
      <div class="toolbar">${lists}</div>
      <p class="muted small">Last sync ${esc(ago(S.last_sync))}${hasTime(S.next_sync) ? " · next in " + esc(until(S.next_sync)) : ""}</p>
      ${body}`;
  }
  function card(e) {
    const m = e.mal;
    const i = S.entries.indexOf(e);
    const season = e.match && e.match.season ? `S${e.match.season} · ` : "";
    const prog = e.total > 0 ? `<div class="mini"><i style="width:${Math.min(100, Math.round((e.have / e.total) * 100))}%"></i></div><span class="s">${e.have}/${e.total} in Library${e.getting ? " · " + e.getting + " downloading" : ""}</span>` : "";
    return `<button class="card" data-detail="${i}">
      <div class="poster">${thumb(m.id)}
        <span class="badge b-${e.status}">${esc(STATE[e.status] || e.status)}</span>${e.override ? `<span class="pin" title="Matched by hand">📌</span>` : ""}</div>
      <div class="body"><span class="t">${esc(m.title)}</span>
        <span class="s">${season}${esc(TYPE[m.media_type] || m.media_type || "")}${m.episodes ? " · " + m.episodes + " eps" : ""}</span>
        <span class="s">${esc(LABEL[m.status] || "")}${m.score ? " · ★ " + m.score + "/10" : ""}</span>${prog}</div></button>`;
  }

  // ---------- detail ----------
  function entryAt(i) { return ui.detailFrom === "preview" ? (S.preview && S.preview.entries[i]) : S.entries[i]; }
  function renderDetail() {
    const e = entryAt(ui.detail);
    if (!e) { closeModal(); return; }
    const m = e.mal, mt = e.match;
    const statusOpts = S.statuses.map((s) => `<option value="${s}" ${m.status === s ? "selected" : ""}>${LABEL[s]}</option>`).join("");
    const scoreOpts = ["0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10"].map((s) => `<option value="${s}" ${String(m.score) === s ? "selected" : ""}>${s === "0" ? "No score" : s}</option>`).join("");
    const season = mt && mt.season ? mt.season : 0;
    const lib = e.title_id ? `<div class="section"><h3>In HolyArrs</h3>
        <p>${esc(e.title_name || mt.name)}${season ? " · season " + season : ""}${e.total ? ` · ${e.have}/${e.total} episodes in the Library` : ""}${e.getting ? ` · ${e.getting} downloading` : ""}</p>
        <label class="check"><input type="checkbox" id="dKeep" ${e.keep ? "checked" : ""}> Keep ${season ? "season " + season : "it"} up to date</label>
        <div class="row"><button class="btn small" data-one="search_one">Search now</button><button class="btn small" data-one="refresh_one">Refresh details</button></div>
        <p class="muted small">Open it from HolyArrs' Library; this page cannot leave its frame.</p></div>` : "";
    const malEdit = S.mal.user && ui.detailFrom !== "family" ? `<div class="section"><h3>Your MyAnimeList entry</h3>
        <div class="row"><label class="field"><span>Status</span><select id="dStatus">${statusOpts}</select></label>
        <label class="field"><span>Score</span><select id="dScore">${scoreOpts}</select></label>
        <label class="field"><span>Episodes watched${m.episodes ? " (of " + m.episodes + ")" : ""}</span><input type="number" id="dWatched" min="0" ${m.episodes ? `max="${m.episodes}"` : ""} value="${m.watched || 0}" style="width:110px"></label></div>
        <button class="btn primary small" id="dSaveMal">Save to MAL</button></div>` : "";
    const fix = `<div class="section"><h3>${e.override ? "Matched by hand" : "Fix match"}</h3>
        ${e.override ? `<p class="muted small">📌 A manual match is in place. <button class="btn small" id="dClearOv">Clear manual match</button></p>` : ""}
        <div class="row"><input type="search" id="fixQ" value="${esc(ui.fixQ != null ? ui.fixQ : m.en || m.title)}" style="flex:1;min-width:180px">
          <select id="fixKind"><option value="show" ${(ui.fixKind || (mt && mt.kind)) !== "movie" ? "selected" : ""}>Show</option><option value="movie" ${(ui.fixKind || (mt && mt.kind)) === "movie" ? "selected" : ""}>Movie</option></select>
          <label class="row small muted">Season <input type="number" id="fixSeason" min="0" max="200" value="${ui.fixSeason != null ? ui.fixSeason : season}" style="width:70px"></label>
          <button class="btn" id="fixGo">Search</button></div>
        <div id="fixResults" class="list" style="margin-top:8px">${fixResultsHTML()}</div></div>`;
    $("#modal").hidden = false;
    $("#modal").innerHTML = `<div class="dialog" role="dialog" aria-modal="true" aria-label="${esc(m.title)}">
      <header><h2>${esc(m.title)}</h2><button class="btn small" data-close>Close</button></header>
      <div class="content"><div class="detail">${thumb(m.id, "big")}
        <div><dl class="kv">
          ${m.en && m.en !== m.title ? `<dt>English</dt><dd>${esc(m.en)}</dd>` : ""}${m.ja ? `<dt>Japanese</dt><dd>${esc(m.ja)}</dd>` : ""}
          <dt>Type</dt><dd>${esc(TYPE[m.media_type] || m.media_type)}${m.episodes ? " · " + m.episodes + " episodes" : ""}${m.year ? " · " + m.year : ""}</dd>
          ${m.mean ? `<dt>MAL score</dt><dd>${m.mean.toFixed(2)}</dd>` : ""}
          <dt>Your list</dt><dd>${esc(LABEL[m.status] || m.status)}${m.score ? " · ★ " + m.score : ""}${m.episodes ? ` · ${m.watched}/${m.episodes} watched` : ""}</dd>
          <dt>Sync</dt><dd><span class="dot d-${e.status}"></span>${esc(STATE[e.status] || e.status)}${e.message ? " — " + esc(e.message) : ""}</dd>
          ${mt ? `<dt>Match</dt><dd>${esc(mt.name)} (${esc(mt.id)}${mt.season ? ", season " + mt.season : ""}) · ${esc({ mapping: "by MAL id", lookup: "by name, " + mt.score + "% alike", override: "by hand" }[mt.source] || mt.source)}</dd>` : ""}
          ${e.monitor && e.monitor !== "all" ? `<dt>Score keeping</dt><dd>${e.monitor === "future" ? "Only episodes still to air" : "Added, nothing kept up to date"}</dd>` : ""}
          <dt>MAL id</dt><dd>${m.id}</dd></dl>
          ${lib}${malEdit}</div></div>${ui.detailFrom === "family" ? "" : fix}</div></div>`;
  }
  function openDetail(i, from) {
    ui.detail = i; ui.detailFrom = from || "dashboard"; ui.fixList = null; ui.fixQ = null; ui.fixKind = null; ui.fixSeason = null;
    renderDetail();
  }
  function closeModal() { ui.detail = null; ui.fixList = null; ui.fixQ = null; ui.fixKind = null; ui.fixSeason = null; $("#modal").hidden = true; $("#modal").innerHTML = ""; }
  function fixSearch() {
    ui.fixQ = $("#fixQ").value;
    ui.fixKind = $("#fixKind").value;
    ui.fixSeason = +$("#fixSeason").value || 0;
    act("lookup", { kind: ui.fixKind, term: ui.fixQ });
  }
  function fixResultsHTML() {
    const rs = ui.fixList;
    if (!rs) return "";
    if (!rs.length) return `<p class="muted">No results. Try the English or Japanese name.</p>`;
    return rs.map((r, k) => `<div class="item"><div class="grow"><b>${esc(r.name)}${r.year ? " (" + r.year + ")" : ""}</b>
          <span class="muted small">${esc(r.id)}${r.language ? " · " + esc(r.language) : ""} — ${esc(r.overview)}</span></div>
          <button class="btn small primary" data-use="${k}">Use this</button></div>`).join("");
  }

  // ---------- sync ----------
  function viewSync() {
    const p = S.prefs, pr = S.preview;
    const lists = S.statuses.map((s) => `<label class="check"><input type="checkbox" data-pref-list="statuses" value="${s}" ${p.statuses.includes(s) ? "checked" : ""}> ${LABEL[s]}</label>`).join("");
    let preview = "";
    if (pr) {
      const g = { pending: [], synced: [], not_found: [], skipped: [], error: [] };
      pr.entries.forEach((e, i) => (g[e.status] || (g[e.status] = [])).push([e, i]));
      const grp = (k, title) => g[k] && g[k].length ? `<details ${k === "pending" ? "open" : ""}><summary><b>${title}</b> (${g[k].length})</summary><div class="list">${g[k].map(([e, i]) => itemRow(e, `data-pdetail="${i}"`)).join("")}</div></details>` : "";
      const rmv = pr.removing || [];
      const rmGrp = rmv.length ? `<details open><summary><b>Would be removed</b> (${rmv.length})</summary><div class="list">${rmv.map((c) => `<div class="item"><div class="grow"><b>${esc(c.name)}</b><span class="muted small">${esc(c.why)}</span></div></div>`).join("")}</div></details>` : "";
      preview = `<div class="panel"><div class="row between"><h2>Sync preview</h2><span class="muted small">${esc(ago(pr.at))}</span></div>
        <p>${g.pending.length} would be added or turned on, ${rmv.length} removed, ${g.synced.length} already in the Library, ${g.not_found.length} not found, ${g.skipped.length} skipped, ${g.error.length} errors. Nothing has been changed yet.</p>
        ${grp("pending", "Would be added")}${rmGrp}${grp("not_found", "Not found")}${grp("error", "Errors")}${grp("synced", "Already in the Library")}${grp("skipped", "Skipped")}
        <div class="row" style="margin-top:12px"><button class="btn primary" data-do="sync">Sync now (${g.pending.length} new${rmv.length ? ", " + rmv.length + " removed" : ""})</button><button class="btn" data-do="dismiss_preview">Dismiss</button></div></div>`;
    }
    const rm = S.removal;
    let removal = `<p class="muted">Finds titles Watashiwomite added whose anime is no longer on any synced MAL list (yours or your family's). Nothing else is ever offered.</p>
      <button class="btn" data-do="removal">Preview candidates</button>`;
    if (rm) {
      const items = rm.items || [];
      removal = rm.error ? `<p class="note bad">${esc(rm.error)}</p>` : !items.length ? `<p class="muted">Nothing to remove: every title Watashiwomite added is still on a list.</p><button class="btn small" data-do="removal">Check again</button>` :
        `<div class="row between"><span>${items.length} candidates · ${ui.removeSel.size} selected</span><span class="row"><button class="btn small" id="rmAll">Select all</button><button class="btn small" id="rmNone">Clear</button></span></div>
        <div class="list" style="margin:8px 0">${items.map((c) => `<label class="item"><input type="checkbox" data-rm="${c.title_id}" ${ui.removeSel.has(c.title_id) ? "checked" : ""}>
          <div class="grow"><b>${esc(c.name)}</b><span class="muted small">${esc(c.kind)} · ${esc(c.mal_name || "MAL #" + c.mal_id)} — ${esc(c.why)}</span></div></label>`).join("")}</div>
        <label class="check"><input type="checkbox" id="rmFiles"> Delete files too (they go to HolyArrs' holding folder first, emptied after its holding days)</label>
        <button class="btn danger" id="rmGo" ${ui.removeSel.size ? "" : "disabled"}>Remove ${ui.removeSel.size} selected</button>`;
    }
    return `${preview}<div class="cols">
      <div class="panel"><h2>Your lists to sync</h2>${lists}
        <p class="muted small">Every entry on these lists is matched by its MAL id and added to the Library when missing.</p>
        <div class="row"><button class="btn" data-do="preview" ${!S.mal.user ? "disabled" : ""}>Preview</button><button class="btn primary" data-do="sync">Sync now</button></div>
        <p class="muted small">Last sync ${esc(ago(S.last_sync))}. ${S.every_hours > 0 ? `Runs every ${S.every_hours} h${hasTime(S.next_sync) ? ", next in " + esc(until(S.next_sync)) : ""}.` : "Scheduled syncs are off (plugin settings)."}</p></div>
      <div class="panel"><h2>Library actions</h2>
        <p class="muted">Run over every synced anime, like the app's Sonarr actions.</p>
        <div class="row"><button class="btn" data-do="search_all">Search missing</button><button class="btn" data-do="refresh_all">Refresh metadata</button></div>
        <p class="muted small">Search missing skips seasons that are already complete.</p></div>
      </div>
      <div class="panel"><h2>Remove from the Library</h2>${removal}</div>`;
  }
  function itemRow(e, attrs) {
    return `<div class="item" ${attrs || ""} style="cursor:pointer">${thumb(e.mal.id)}
      <div class="grow"><b>${esc(e.mal.title)}</b><span class="muted small"><span class="dot d-${e.status}"></span>${esc(STATE[e.status] || e.status)}${e.match ? " · " + esc(e.match.name) + (e.match.season ? " S" + e.match.season : "") : ""}${e.message ? " — " + esc(e.message) : ""}</span></div></div>`;
  }

  // ---------- family ----------
  function viewFamily() {
    const p = S.prefs;
    const lists = S.statuses.map((s) => `<label class="check"><input type="checkbox" data-pref-list="family_statuses" value="${s}" ${p.family_statuses.includes(s) ? "checked" : ""}> ${LABEL[s]}</label>`).join("");
    const codes = (S.codes || []).map((c) => `<div class="item"><div class="grow"><b>${esc(c.mal_user)}</b><span class="muted small">${c.for ? "For " + esc(c.for) + " · " : ""}Code ${esc(c.code)} · runs out ${esc(when(c.expires))}</span></div></div>`).join("");
    const people = (S.people || []).map((ps) => {
      const n = (k) => (ps.entries || []).filter((e) => e.status === k).length;
      const open = ui.famOpen.has(ps.user_id);
      return `<div class="panel"><div class="row between"><div><h3>${esc(ps.name)} <span class="muted small">MAL: ${esc(ps.mal_user)}</span></h3>
          <span class="muted small">Synced ${esc(ago(ps.last_sync))} · ${n("synced")} in the Library · ${n("asked")} requested · ${n("not_found")} not found${n("limit") ? " · " + n("limit") + " waiting on the weekly limit" : ""}</span></div>
          <span class="row"><button class="btn small" data-fam="${ps.user_id}">${open ? "Hide" : "Show"} list</button><button class="btn small danger" data-unlink="${ps.user_id}">Unlink</button></span></div>
        ${ps.error ? `<p class="note bad">${esc(ps.error)}</p>` : ""}
        ${open ? `<div class="list" style="margin-top:8px">${(ps.entries || []).map((e, i) => `<div class="item">${thumb(e.mal.id)}
          <div class="grow"><b>${esc(e.mal.title)}</b><span class="muted small"><span class="dot d-${e.status}"></span>${esc(STATE[e.status] || e.status)} · ${esc(LABEL[e.mal.status] || "")}${e.message ? " — " + esc(e.message) : ""}</span></div>
          ${e.status === "asked" ? `<button class="btn small" data-forget="${ps.user_id}:${e.mal.id}" title="Ask again at the next sync">Ask again</button>` : ""}</div>`).join("")}</div>` : ""}</div>`;
    }).join("");
    return `<div class="cols"><div class="panel"><h2>Family lists</h2>
        <label class="check"><input type="checkbox" data-pref="family_on" ${p.family_on ? "checked" : ""}> Turn linked people's MAL lists into requests</label>
        <p class="muted small">Requests are made as each person, so their weekly limits and your approval apply. Each anime is asked for once.</p>
        <h3>Their lists to read</h3>${lists}</div>
      <div class="panel"><h2>Link someone</h2>
        <ol class="steps"><li>Type their MyAnimeList user name (their list must be public), pick their HolyArrs account, and make a code.</li>
          <li>Give them the code. In HolyArrs they open <b>My account → Linked plugins</b> and enter it.</li>
          <li>The next sync reads their list.</li></ol>
        <div class="row"><input type="text" id="linkUser" placeholder="MAL user name" value="${esc(ui.linkUser || "")}" style="flex:1;min-width:140px">
          <select id="linkWho"><option value="">Whose list is it?</option>${(S.users || []).filter((u) => u.name !== "owner").map((u) => `<option value="${u.id}" ${String(ui.linkWho) === String(u.id) ? "selected" : ""}>${esc(u.name)}</option>`).join("")}</select>
          <button class="btn primary" id="linkGo">Make code</button></div>
        ${(S.users || []).length <= 1 ? `<p class="muted small">Only people with a HolyArrs account can be picked. Family members get one by signing in with Cloudflare once.</p>` : ""}
        <div id="linkOut" style="margin-top:10px">${linkHTML()}</div>
        ${codes ? `<h3 style="margin-top:12px">Codes waiting</h3><div class="list">${codes}</div>` : ""}</div></div>
      ${waiting()}${people || (waiting() ? "" : `<div class="empty">No one has linked yet.</div>`)}`;
  }

  function waiting() {
    const synced = new Set((S.people || []).map((p) => p.user_id));
    const w = (S.assigned || []).filter((a) => !synced.has(a.user_id));
    if (!w.length) return "";
    return `<div class="panel"><h3>Linked, not synced yet</h3><div class="list">${w.map((a) => `<div class="item"><div class="grow"><b>${esc(a.name)}</b>
      <span class="muted small">MAL: ${esc(a.mal_user)} · read at the next sync, once they've entered their code</span></div>
      <button class="btn small danger" data-unlink="${a.user_id}">Remove</button></div>`).join("")}</div></div>`;
  }
  function linkHTML() {
    const l = ui.link;
    if (!l) return "";
    if (l.error) return `<p class="note bad">${esc(l.error)}</p>`;
    return `<p>Code for <b>${esc(l.user)}</b>:</p><span class="code">${esc(l.code)}</span><p class="muted small">Runs out ${esc(when(l.expires))}. They enter it in HolyArrs → My account → Linked plugins.</p>`;
  }

  // ---------- history ----------
  function viewHistory() {
    const h = S.history || [];
    if (!h.length) return `<div class="empty">No syncs yet.</div>`;
    return `<div class="panel"><div class="row between"><h2>Sync history</h2><button class="btn small" data-do="clear_history">Clear</button></div>
      <div style="overflow-x:auto"><table><thead><tr><th>When</th><th>List</th><th>Total</th><th>In Library</th><th>Added</th><th>Requested</th><th>Seasons on</th><th>Removed</th><th>Not found</th><th>Errors</th><th>Skipped</th><th>Took</th></tr></thead><tbody>
      ${h.map((r) => `<tr><td>${esc(when(r.at))}</td><td>${esc(r.who === "you" ? "Yours" : r.who)}</td>${r.error ? `<td colspan="10" style="color:var(--bad)">${esc(r.error)}</td>` :
        `<td>${r.total}</td><td>${r.synced}</td><td>${r.added}</td><td>${r.asked}</td><td>${r.seasons}</td><td>${r.removed || 0}</td><td>${r.not_found}</td><td>${r.errors}</td><td>${r.skipped}</td><td>${esc(r.took)}</td>`}</tr>`).join("")}
      </tbody></table></div></div>`;
  }

  // ---------- settings ----------
  function viewSettings() {
    const p = S.prefs, m = S.mal;
    const chk = (k, label, help) => `<label class="check"><input type="checkbox" data-pref="${k}" ${p[k] ? "checked" : ""}><span>${label}${help ? `<br><span class="muted small">${help}</span>` : ""}</span></label>`;
    const sel = (k, items, kind) => `<select data-pref-num="${k}"><option value="0">HolyArrs' default</option>${items.filter((x) => !kind || !x.kind || x.kind === kind || (x.kinds || []).includes(kind)).map((x) => `<option value="${x.id}" ${p[k] === x.id ? "selected" : ""}>${esc(x.label || x.name || x.path)}${x.path && x.label ? " (" + esc(x.path) + ")" : ""}</option>`).join("")}</select>`;
    let account;
    if (!m.configured) {
      account = `<p class="note warn">No Client ID yet. Add it in this plugin's settings on the Plugins page.</p>`;
    } else if (m.user) {
      account = `<p>Signed in as <b>${esc(m.user)}</b>.</p><button class="btn danger" data-do="logout">Sign out of MAL</button>
        <p class="muted small">Signing out keeps your synced data and settings.</p>`;
    } else {
      account = `<ol class="steps"><li><button class="btn primary" data-do="login_start">Start sign-in</button></li>
        <li>Copy this address into a new browser tab and allow access:<textarea id="loginUrl" readonly placeholder="Press Start sign-in">${esc(ui.loginUrl || "")}</textarea></li>
        <li>MAL sends you to <b>${esc(m.redirect)}</b> (the page may not load; that's fine). Copy that whole address from the address bar and paste it here:
          <textarea id="loginPaste" placeholder="${esc(m.redirect)}?code=…"></textarea></li>
        <li><button class="btn primary" id="loginFinish">Finish sign-in</button></li></ol>`;
    }
    return `<div class="cols">
      <div class="panel"><h2>MyAnimeList account</h2>${account}
        <details class="small" style="margin-top:10px"><summary>Setting up the MAL API client</summary>
          <ol class="steps"><li>On myanimelist.net/apiconfig choose <b>Create ID</b>.</li>
          <li>App Type <b>other</b> needs no secret; <b>web</b> gives one for the Client Secret setting.</li>
          <li>App Redirect URL: exactly the plugin's <b>MAL App Redirect URL</b> setting (now <b>${esc(m.redirect)}</b>).</li>
          <li>Put the Client ID (and secret, for web) in the plugin settings, save, and reopen this page.</li></ol></details></div>
      <div class="panel"><h2>Adding to the Library</h2>
        ${chk("list_seasons", "Only the seasons on the list", "Season 2 on MAL keeps just season 2 up to date. Off: the whole show.")}
        ${chk("search_on_add", "Search when added")}
        <label class="field"><span>Shows go to</span>${sel("show_folder", S.folders || [], "show")}</label>
        <label class="field"><span>Movies go to</span>${sel("movie_folder", S.folders || [], "movie")}</label>
        <label class="field"><span>Pick rules for shows</span>${sel("show_rules", S.rules || [], "show")}</label>
        <label class="field"><span>Pick rules for movies</span>${sel("movie_rules", S.rules || [], "movie")}</label></div>
      <div class="panel"><h2>Taking things back out</h2>
        ${chk("auto_remove", "Remove anime that leave your synced lists", "Only titles Watashiwomite added. Their downloads are cancelled. Preview shows what would go.")}
        ${chk("keep_completed", "Keep anime you mark Completed on MAL")}
        ${chk("remove_files", "Also delete their files", "Imported files go to HolyArrs' holding folder first and are emptied after its holding days. Off: the files stay on disk.")}</div>
      <div class="panel"><h2>Episode type filters</h2>
        ${chk("skip_ovas", "Skip OVAs")}${chk("skip_specials", "Skip specials")}${chk("skip_movies", "Skip movies")}
        ${chk("only_main", "Only main series", "TV and ONA series only.")}</div>
      <div class="panel"><h2>Score-based keeping</h2>
        ${chk("score_monitor", "Keep up to date by your MAL score", "Unscored anime are always kept up to date.")}
        <div class="row"><label class="field"><span>High (≥): every episode</span><input type="number" min="1" max="10" data-pref-num="score_high" value="${p.score_high}" style="width:90px"></label>
        <label class="field"><span>Medium (≥): episodes still to air</span><input type="number" min="1" max="10" data-pref-num="score_med" value="${p.score_med}" style="width:90px"></label></div>
        <p class="muted small">Below medium: added, but nothing is searched or kept up to date.</p></div>
      <div class="panel"><h2>Alerts</h2>${chk("notify", "Send an Alert when a sync adds anime", "Through HolyArrs' own Alerts, at most 20 an hour.")}</div>
      <div class="panel"><h2>Matching data</h2>
        <p>${S.mapping.count ? `${S.mapping.count.toLocaleString()} MAL entries mapped, fetched ${esc(ago(S.mapping.fetched))}.` : "Not fetched yet."} It comes from the community anime-lists project and is read again weekly.</p>
        <button class="btn" data-do="remap">Fetch now</button>
        <p class="muted small">Watashiwomite ${esc(S.version)}. Schedule and MAL client live in the plugin settings.</p></div>
      <div class="panel"><h2>Connection test</h2>
        <p class="muted small">For when buttons on this page don't respond. Each test loads a page inside this frame; open Watashiwomite from the sidebar again afterwards.</p>
        <div class="row"><button class="btn" id="diagTrace">1. Reach Cloudflare</button><button class="btn" id="diagId">2. Sign-in cookie</button><button class="btn" id="diagSelf">3. Reload this page</button></div></div></div>`;
  }
  function savePrefs(change) {
    act("prefs", Object.assign({}, S.prefs, change), "Saved");
  }

  // ---------- events ----------
  document.addEventListener("click", (ev) => {
    const t = ev.target.closest("button, a, [data-detail], [data-pdetail]");
    if (!t) { if (ev.target === $("#modal")) closeModal(); return; }
    const d = t.dataset;
    if (d.tab) { ev.preventDefault(); ui.tab = d.tab; render(); return; }
    if (d.filter) { ui.filter = ui.filter === d.filter ? "all" : d.filter; render(); return; }
    if (d.list) { ui.list = d.list; render(); return; }
    if (t.matches("[data-detail]")) { openDetail(+d.detail); return; }
    if (t.matches("[data-pdetail]")) { openDetail(+d.pdetail, "preview"); return; }
    if (t.matches("[data-close]")) { closeModal(); return; }
    if (t.id === "refresh") { refresh(); return; }
    if (t.id === "diagTrace") { location.replace("/cdn-cgi/trace"); return; }
    if (t.id === "diagId") { location.replace("/cdn-cgi/access/get-identity"); return; }
    if (t.id === "diagSelf") { location.replace(location.pathname.split("/").slice(0, 5).join("/") + "/index.html"); return; }
    if (d.do) {
      const name = d.do;
      if (name === "logout" && !confirm("Sign out of MyAnimeList?")) return;
      if (name === "removal") { ui.removeSel.clear(); ui.awaitRemoval = true; ui.tries = 0; }
      const msgs = { sync: "Sync started", preview: "Preview started", search_all: "Searching missing episodes", refresh_all: "Refreshing metadata", remap: "Fetching the mapping", logout: "Signed out", clear_history: "History cleared", login_start: "" };
      act(name, null, msgs[name]);
      return;
    }
    if (t.id === "loginFinish") { act("login_finish", { pasted: $("#loginPaste").value }); return; }
    if (t.id === "fixGo") { fixSearch(); return; }
    if (t.matches("[data-use]")) {
      const e = entryAt(ui.detail), r = ui.fixList[+d.use];
      const season = +$("#fixSeason").value || 0;
      const args = { mal_id: e.mal.id, kind: $("#fixKind").value, id: r.id, name: r.name, season };
      closeModal();
      act("override", args, "Match saved; the next sync uses it");
      return;
    }
    if (t.id === "dClearOv") { const e = entryAt(ui.detail); closeModal(); act("clear_override", { mal_id: e.mal.id }, "Manual match cleared"); return; }
    if (t.id === "dSaveMal") {
      const e = entryAt(ui.detail);
      act("mal_status", { mal_id: e.mal.id, status: $("#dStatus").value, score: +$("#dScore").value, watched: +$("#dWatched").value }, "Saved to MyAnimeList");
      return;
    }
    if (d.one) {
      const e = entryAt(ui.detail);
      act(d.one, { title_id: e.title_id, season: e.match && S.prefs.list_seasons ? e.match.season || 0 : 0 }, d.one === "search_one" ? "Search started" : "Refresh started");
      return;
    }
    if (t.id === "rmAll") { (S.removal.items || []).forEach((c) => ui.removeSel.add(c.title_id)); render(); return; }
    if (t.id === "rmNone") { ui.removeSel.clear(); render(); return; }
    if (t.id === "rmGo") {
      const files = $("#rmFiles").checked;
      if (!confirm(`Remove ${ui.removeSel.size} titles from the Library${files ? " and send their files to the holding folder" : ""}?`)) return;
      const ids = [...ui.removeSel];
      ui.removeSel.clear();
      act("remove", { ids, delete_files: files }, "Removing…");
      return;
    }
    if (t.id === "linkGo") {
      ui.linkUser = $("#linkUser").value.trim();
      ui.linkWho = $("#linkWho").value;
      if (!ui.linkWho) { toast("Pick whose list it is", true); return; }
      act("link", { mal_user: ui.linkUser, user_id: +ui.linkWho });
      return;
    }
    if (d.unlink) {
      if (!confirm("Unlink this person? Their requests stay; their list is no longer read.")) return;
      act("unlink", { user_id: +d.unlink }, "Unlinked");
      return;
    }
    if (d.fam) { const id = +d.fam; ui.famOpen.has(id) ? ui.famOpen.delete(id) : ui.famOpen.add(id); refresh(); return; }
    if (d.forget) { const [u, m] = d.forget.split(":"); act("forget_asked", { user_id: +u, mal_id: +m }, "It will be asked again at the next sync"); return; }
  });
  document.addEventListener("change", (ev) => {
    const t = ev.target, d = t.dataset;
    if (d.pref) { savePrefs({ [d.pref]: t.checked }); return; }
    if (d.prefNum) { savePrefs({ [d.prefNum]: +t.value || 0 }); return; }
    if (d.prefList) {
      const k = d.prefList;
      const cur = new Set(S.prefs[k]);
      t.checked ? cur.add(t.value) : cur.delete(t.value);
      savePrefs({ [k]: S.statuses.filter((s) => cur.has(s)) });
      return;
    }
    if (d.rm) { const id = +d.rm; t.checked ? ui.removeSel.add(id) : ui.removeSel.delete(id); render(); return; }
    if (t.id === "dKeep") {
      const e = entryAt(ui.detail);
      act("keep", { title_id: e.title_id, season: e.match && S.prefs.list_seasons ? e.match.season || 0 : 0, on: t.checked }, t.checked ? "Kept up to date" : "No longer kept up to date");
    }
  });
  document.addEventListener("input", (ev) => {
    if (ev.target.id === "q") { ui.q = ev.target.value; render(); }
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && ui.detail != null) closeModal();
    if (ev.key === "Enter" && ev.target.id === "fixQ") fixSearch();
    if (ev.key === "Enter" && ev.target.id === "linkUser") $("#linkGo").click();
  });

  // ---------- start: show the result of the action that brought us here ----------
  const r = BOOT.result;
  if (r) {
    if (r.cmd === "lookup") { ui.fixList = r.ok ? r.data || [] : null; }
    if (r.cmd === "login_start" && r.ok) ui.loginUrl = r.data;
    if (r.cmd === "link") ui.link = r.ok ? { user: ui.linkUser, code: r.data.code, expires: r.data.expires } : { error: r.error };
    if (r.cmd === "login_finish" && r.ok) { ui.loginUrl = ""; toast("Signed in to MyAnimeList as " + r.data); }
    if (!r.ok && r.cmd !== "link") toast(r.error || "That did not work", true);
    else if (r.ok && ui.okMsg) toast(ui.okMsg);
  }
  ui.okMsg = "";
  // Plain reloads (v/) carry no result: keep the last search results only when coming from one.
  if (!r || r.cmd !== "lookup") ui.fixList = null;
  if (ui.awaitRemoval && S.removal) ui.awaitRemoval = false;
  render();
  if (ui.detail != null) renderDetail();
  if (r && r.cmd === "login_start" && r.ok) setTimeout(() => { const el = $("#loginUrl"); if (el) { el.focus(); el.select(); } }, 50);
  // Follow running work; HolyArrs' page address lasts ten minutes from opening.
  if (S.progress && S.progress.running) setTimeout(refresh, 2000);
  else if (ui.awaitRemoval && ui.tries++ < 20) setTimeout(refresh, 1500);
  if (Date.now() - ui.openedAt > 9 * 60 * 1000) toast("This page's address runs out after ten minutes. If an action stops working, open Watashiwomite again from the sidebar.", true);
})();
