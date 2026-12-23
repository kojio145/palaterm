// Log-viewer window (child process: PalaTerm.exe --view <file>). Shows one
// log file read-only in its own OS window, with find, font zoom and an
// optional follow mode for a log that is still being written (an interactive
// session's). Loaded in every window; only runs when Viewer is bound.
// User-visible strings are Japanese source text wrapped in t() (see i18n.js).

async function bootViewerWindow() {
  document.getElementById("lock").classList.add("hidden");
  document.getElementById("app").classList.add("hidden");
  document.body.style.background = "var(--bg)";
  const V = () => window.go.main.Viewer;
  const doc = await V().Load();
  const wrap = h(`<div style="position:fixed;inset:0;display:flex;flex-direction:column;background:var(--bg);font-family:'Segoe UI',sans-serif">
    <div style="display:flex;align-items:center;gap:8px;padding:6px 12px;background:var(--bg);border-bottom:1px solid var(--border)">
      <div style="color:var(--text);font-size:13px;font-weight:600;flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" data-tip="${esc(doc.path)}">${esc(t("ログ"))}: ${esc(doc.name)}</div>
      <span id="lv-note" class="pill ok hidden"></span>
      <select id="lv-cmd" style="width:auto;max-width:260px;font-size:12px;padding:2px 6px" data-tip="${esc(t("ログの中で打ったコマンドの場所へ移動します"))}"></select>
      <label style="display:flex;align-items:center;gap:5px;color:#c7d0dc;font-size:12px;white-space:nowrap"><input type="checkbox" id="lv-wrap" style="width:auto"> ${esc(t("折り返し"))}</label>
      <label style="display:flex;align-items:center;gap:5px;color:#c7d0dc;font-size:12px;white-space:nowrap"><input type="checkbox" id="lv-follow" style="width:auto"> ${esc(t("自動更新（追記を追う）"))}</label>
      <button class="btn sm" id="lv-reload">${esc(t("再読み込み"))}</button>
      <button class="btn sm" id="lv-color" data-tip="${esc(t("文字色・背景色を変えます（この PC のすべてのログ表示窓に反映）"))}">${esc(t("色"))}</button>
      <button class="btn sm" id="lv-font-dec" data-tip="${esc(t("文字を小さく（Ctrl+-）"))}">A−</button>
      <button class="btn sm" id="lv-font-inc" data-tip="${esc(t("文字を大きく（Ctrl++）"))}">A+</button>
      <button class="btn sm" id="lv-find" data-tip="${esc(t("検索（Ctrl+F）"))}">${esc(t("検索"))}</button>
      <button class="btn sm" id="lv-copy">${esc(t("全文コピー"))}</button>
      <button class="btn sm" id="lv-folder" data-tip="${esc(t("このログがあるフォルダを開きます"))}">${esc(t("フォルダを開く"))}</button>
    </div>
    <div id="lv-findbar" class="hidden" style="display:flex;align-items:center;gap:6px;padding:4px 12px;background:#161c25;border-bottom:1px solid var(--border);font-size:12px">
      <input id="lv-find-in" placeholder="${esc(t("検索（Enter=次 / Shift+Enter=前 / Esc=閉じる）"))}" style="flex:1;max-width:420px;background:#0b0e13;color:var(--text);border:1px solid var(--border);border-radius:6px;padding:4px 8px;font-size:12px">
      <span id="lv-find-n" class="muted" style="min-width:70px"></span>
      <button class="btn sm" id="lv-find-prev" data-tip="${esc(t("前を検索（Shift+Enter）"))}">▲</button>
      <button class="btn sm" id="lv-find-next" data-tip="${esc(t("次を検索（Enter）"))}">▼</button>
      <button class="btn sm" id="lv-find-close" data-tip="${esc(t("閉じる（Esc）"))}">✕</button>
    </div>
    <div id="lv-body" style="flex:1;min-height:0;position:relative;background:#0b0e13">
      <div id="lv-hl" aria-hidden="true" style="position:absolute;left:0;top:0;right:0;bottom:0;overflow:hidden;box-sizing:border-box;padding:10px 14px;font-family:Consolas,monospace;font-size:12px;white-space:pre;overflow-wrap:break-word;color:transparent;pointer-events:none"></div>
      <textarea id="lv-text" readonly spellcheck="false" style="position:absolute;inset:0;width:100%;height:100%;box-sizing:border-box;resize:none;background:transparent;color:#cbd5e1;border:none;padding:10px 14px;font-family:Consolas,monospace;font-size:12px;white-space:pre;overflow:auto;outline:none"></textarea>
    </div>
    <div id="lv-status" class="muted" style="font-size:11px;padding:3px 12px;border-top:1px solid var(--border)"></div>
  </div>`);
  document.body.appendChild(wrap);
  const ta = document.getElementById("lv-text"), note = document.getElementById("lv-note"), status = document.getElementById("lv-status");
  // lv-hl is a copy of the text behind the textarea, in the same font,
  // padding and wrapping, scrolled with it: the find marks its matches there
  // (a textarea cannot colour parts of its text). Its text is transparent;
  // only the marks show through. Filled by the find below, else empty.
  const lvBody = document.getElementById("lv-body"), hl = document.getElementById("lv-hl");
  let refind = () => {}; // set by the find: repaints its marks after the text changed
  let lineMarked = false; // the backdrop holds a mark on the line opened at (gotoLine)
  // 表示の色: by default a light page, unlike the black terminal, so a log
  // is never taken for a live session (colors.js).
  const applyColors = c => { lvBody.style.background = c.bg; ta.style.color = c.fg; };
  applyColors(screenColors("viewer"));
  onScreenColors("viewer", applyColors);
  document.getElementById("lv-color").onclick = e => openScreenColorPanel("viewer", e.currentTarget, applyColors, () => ta.focus());
  let noteTimer = null;
  // kind "err" shows red and stays long enough to be read.
  function flash(text, kind) { note.textContent = text; note.className = "pill " + (kind || "ok"); clearTimeout(noteTimer); noteTimer = setTimeout(() => note.classList.add("hidden"), kind === "err" ? 6000 : 1500); }
  function show(d, keepPos) {
    const atBottom = ta.scrollTop + ta.clientHeight >= ta.scrollHeight - 4;
    const top = ta.scrollTop;
    // A selection survives the reload (自動更新 rewrites the text every few
    // seconds while a live log grows, which used to drop it mid-copy).
    const selA = ta.selectionStart, selB = ta.selectionEnd;
    const hadSel = keepPos && selB > selA;
    ta.value = d.err ? t("ログを開けません") + ": " + terr(d.err) : d.text;
    if (hadSel) { ta.setSelectionRange(selA, selB); keepPos = true; }
    const lines = d.text ? d.text.split(/\r\n|\r|\n/).length : 0;
    status.textContent = d.err ? "" : t("{n} 行 / {c} 文字", { n: lines.toLocaleString(), c: d.text.length.toLocaleString() }) + "　" + d.path;
    if (!keepPos || (atBottom && !hadSel)) ta.scrollTop = ta.scrollHeight; else ta.scrollTop = top;
    // The line mark no longer sits on its line once the text changed.
    if (lineMarked) { hl.textContent = ""; lineMarked = false; }
    refind();
    fillCmds(d.err ? [] : d.commands || []);
  }
  // コマンドへ移動: the commands typed in the log (Viewer.Load, the prompt
  // lines the comparison window lists), in the order typed. Filled again
  // with the text, the choice kept when that command is still there. The
  // same item chosen again jumps again: the select is reset to its
  // placeholder when it opens (as the comparison window's).
  const cmdSel = document.getElementById("lv-cmd");
  let cmdSig = null, cmdPending = null; // cmdPending: a list that came while the select was open
  function fillCmds(cmds) {
    const sig = cmds.map(c => c.line + "\t" + c.name).join("\n");
    // Not while the list is open (自動更新 would rebuild it under the
    // mouse): the next load fills it.
    if (document.activeElement === cmdSel) { cmdPending = cmds; return; }
    cmdPending = null;
    if (sig === cmdSig) return;
    cmdSig = sig;
    const keep = cmdSel.value || cmdSel.dataset.last || "";
    cmdSel.innerHTML = `<option value="">${esc(t("-- コマンドへ移動 ({n}) --", { n: cmds.length }))}</option>` + cmds.map(c => `<option value="${c.line}">${esc(c.name)}</option>`).join("");
    cmdSel.disabled = !cmds.length;
    if (keep && cmds.some(c => String(c.line) === keep)) cmdSel.value = keep;
    cmdSel.dataset.last = "";
  }
  cmdSel.addEventListener("mousedown", () => { cmdSel.dataset.last = cmdSel.value; cmdSel.value = ""; });
  cmdSel.addEventListener("blur", () => {
    if (!cmdSel.value && cmdSel.dataset.last) cmdSel.value = cmdSel.dataset.last;
    if (cmdPending) setTimeout(() => { if (cmdPending && document.activeElement !== cmdSel) fillCmds(cmdPending); }, 0);
  });
  cmdSel.addEventListener("change", () => { if (cmdSel.value) gotoLine(parseInt(cmdSel.value, 10)); });
  show(doc, false);
  async function reload(auto) {
    const d = await V().Load();
    if (d.text !== ta.value) { show(d, true); if (!auto) flash(t("再読み込みしました")); }
    else if (!auto) flash(t("変更なし"));
  }
  document.getElementById("lv-reload").onclick = () => reload(false);
  // Long lines (a FortiGate config line, a routing table) wrap on request;
  // the choice is remembered per PC.
  const wrapBox = document.getElementById("lv-wrap");
  try { wrapBox.checked = localStorage.getItem("palaterm_viewer_wrap") === "1"; } catch (e) {}
  const applyWrap = () => { [ta, hl].forEach(el => { el.style.whiteSpace = wrapBox.checked ? "pre-wrap" : "pre"; el.style.wordBreak = wrapBox.checked ? "break-all" : ""; }); };
  wrapBox.onchange = () => { applyWrap(); try { localStorage.setItem("palaterm_viewer_wrap", wrapBox.checked ? "1" : "0"); } catch (e) {} };
  applyWrap();
  // Follow mode: every 2 s ask whether the file changed (its size and time,
  // Viewer.Changed) and load the text only then — the whole text used to
  // cross from the backend every 2 s, to be compared here. A poll still
  // running (a big log) is not joined by the next. On by default when the
  // file is still being written (it was opened from a live interactive
  // session), off otherwise.
  const follow = document.getElementById("lv-follow");
  follow.checked = !!doc.live;
  let polling = false;
  setInterval(async () => {
    if (!follow.checked || polling) return;
    polling = true;
    try { if (await V().Changed()) await reload(true); } catch (e) { /* the next tick asks again */ } finally { polling = false; }
  }, 2000);
  document.getElementById("lv-folder").onclick = () => V().OpenFolder().catch(e => flash(t("フォルダを開けません") + ": " + terr(e), "err"));
  // The whole text through the clipboard (copyText, app.js), not a select
  // of the textarea: selecting it scrolled the log to its top, and the place
  // being read was lost.
  const copyAll = () => copyText(ta.value, t("コピーしました"));
  document.getElementById("lv-copy").onclick = copyAll;
  // Right-click: 選択した文字をコピー (app.js) plus 全文コピー.
  ctxExtraItems = () => [[t("全文コピー"), copyAll]];

  // Font size (its own key; wireFontZoom, app.js).
  const zoom = wireFontZoom("palaterm_viewer_font", px => { ta.style.fontSize = px + "px"; hl.style.fontSize = px + "px"; }, { def: 12 });
  zoom.set(zoom.size);
  zoom.buttons(document.getElementById("lv-font-inc"), document.getElementById("lv-font-dec"));
  zoom.wheel(ta);

  // Find: case-insensitive. Every match is marked in the backdrop (lv-hl) as
  // the query is typed, the current one in a stronger colour, and Enter
  // walks them. The textarea's own selection used to be the only sign of a
  // match, and it is invisible while the find box has the keyboard — the
  // match was found but could not be seen (2026-10-27).
  const bar = document.getElementById("lv-findbar"), fin = document.getElementById("lv-find-in"), fn = document.getElementById("lv-find-n");
  let matches = [], idx = -1, lastQ = "", marks = [];
  const maxMarks = 20000; // more matches than this: only the current one is drawn
  function collect(q) { const res = []; if (!q) return res; const lq = q.toLowerCase(), s = ta.value.toLowerCase(); let i = 0; while ((i = s.indexOf(lq, i)) >= 0) { res.push(i); i += lq.length; } return res; }
  const syncScroll = () => { hl.scrollTop = ta.scrollTop; hl.scrollLeft = ta.scrollLeft; };
  ta.addEventListener("scroll", syncScroll);
  // The backdrop stops short of the textarea's scrollbars, so wrapped lines
  // break where the textarea breaks them.
  const fitBackdrop = () => { hl.style.right = (ta.offsetWidth - ta.clientWidth) + "px"; hl.style.bottom = (ta.offsetHeight - ta.clientHeight) + "px"; syncScroll(); };
  new ResizeObserver(fitBackdrop).observe(ta);
  function paint() {
    marks = []; lineMarked = false;
    if (!matches.length) { hl.textContent = ""; fitBackdrop(); return; }
    const s = ta.value, n = lastQ.length;
    const draw = matches.length <= maxMarks ? matches : [matches[Math.max(idx, 0)]];
    let html = "", pos = 0;
    draw.forEach(m => { html += esc(s.slice(pos, m)) + '<mark class="lv-m">' + esc(s.slice(m, m + n)) + "</mark>"; pos = m + n; });
    hl.innerHTML = html + esc(s.slice(pos));
    marks = [...hl.querySelectorAll("mark")];
    fitBackdrop();
  }
  // markCurrent colours the current match and reports the count; it returns
  // that mark (null when there is none to go to).
  function markCurrent() {
    marks.forEach(el => el.classList.remove("lv-cur"));
    if (!matches.length) { fn.textContent = lastQ ? t("該当なし") : ""; return null; }
    if (idx < 0) { fn.textContent = t("{n} 件", { n: matches.length.toLocaleString() }); return null; }
    const el = marks.length === matches.length ? marks[idx] : marks[0];
    if (el) el.classList.add("lv-cur");
    fn.textContent = `${idx + 1} / ${matches.length}`;
    return el;
  }
  function showMatch() {
    const el = markCurrent();
    if (!el) return;
    const m = matches[idx];
    ta.setSelectionRange(m, m + lastQ.length);
    // The mark's place in the backdrop is the match's place in the textarea.
    ta.scrollTop = Math.max(0, el.offsetTop - ta.clientHeight / 2);
    if (el.offsetLeft < ta.scrollLeft + 20 || el.offsetLeft > ta.scrollLeft + ta.clientWidth - 40) ta.scrollLeft = Math.max(0, el.offsetLeft - ta.clientWidth / 3);
  }
  function search(q) { lastQ = q; matches = collect(q); idx = -1; paint(); }
  function findNext(dir) {
    const q = fin.value;
    if (q !== lastQ) search(q);
    if (!matches.length) { showMatch(); return; }
    idx = (idx + dir + matches.length) % matches.length;
    if (matches.length > maxMarks) paint();
    showMatch(); fin.focus();
  }
  // Typing marks as it goes (a moment after the last key, for a big log);
  // the text changing underneath (自動更新) keeps the marks in step.
  let typeTimer = null;
  fin.addEventListener("input", () => { clearTimeout(typeTimer); typeTimer = setTimeout(() => { search(fin.value); markCurrent(); }, 120); });
  refind = () => { if (!lastQ) return; matches = collect(lastQ); if (idx >= matches.length) idx = matches.length - 1; paint(); markCurrent(); };
  function openFind() { bar.classList.remove("hidden"); fin.focus(); fin.select(); if (fin.value && fin.value !== lastQ) { search(fin.value); markCurrent(); } }
  function closeFind() { bar.classList.add("hidden"); lastQ = ""; matches = []; idx = -1; paint(); fn.textContent = ""; ta.focus(); }
  document.getElementById("lv-find").onclick = openFind;
  document.getElementById("lv-find-next").onclick = () => findNext(1);
  document.getElementById("lv-find-prev").onclick = () => findNext(-1);
  document.getElementById("lv-find-close").onclick = closeFind;
  fin.addEventListener("keydown", e => { if (e.isComposing || e.keyCode === 229) return; if (e.key === "Enter") { e.preventDefault(); findNext(e.shiftKey ? -1 : 1); } else if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); closeFind(); } });
  document.addEventListener("keydown", e => {
    if (e.ctrlKey && (e.key === "f" || e.key === "F" || e.code === "KeyF")) { e.preventDefault(); openFind(); return; }
    if (zoom.key(e)) { e.preventDefault(); return; }
    // Esc closes an open find bar first, the window only after that (as the diff window).
    if (e.key === "Escape" && !(e.isComposing || e.keyCode === 229) && !document.getElementById("sc-pop")) { if (!bar.classList.contains("hidden")) closeFind(); else V().Close(); }
  });
  // Opened at a line (a grep hit), or sent one later (viewer:line: the grep
  // window reusing this window for another hit in the same file): that
  // line selected and in the middle of the view, its number shown for a
  // moment. Its place is measured on the backdrop, with a mark on the line
  // there, as the find does: the textarea's line-height is "normal" (no
  // number to multiply by) and a wrapped line takes several rows, so
  // n × line-height scrolled to the wrong place and the line was off
  // screen. The mark also shows the line while the keyboard is elsewhere.
  function gotoLine(n) {
    if (!(n > 0) || !ta.value) return;
    const ls = ta.value.split("\n");
    n = Math.min(n, ls.length);
    let off = 0;
    for (let i = 0; i < n - 1; i++) off += ls[i].length + 1;
    const end = off + ls[n - 1].length;
    const s = ta.value;
    hl.innerHTML = esc(s.slice(0, off)) + '<mark class="lv-line">' + (esc(s.slice(off, end)) || " ") + "</mark>" + esc(s.slice(end));
    lineMarked = true;
    fitBackdrop();
    ta.focus();
    ta.setSelectionRange(off, end);
    const el = hl.querySelector("mark.lv-line");
    if (el) { ta.scrollTop = Math.max(0, el.offsetTop - ta.clientHeight / 2); ta.scrollLeft = 0; syncScroll(); }
    if (lastQ) refind(); // a find in progress gets its marks back (the selection stays on the line)
    flash(t("{n} 行目", { n }));
  }
  if (doc.line > 0 && !doc.err) gotoLine(doc.line);
  rt().EventsOn("viewer:line", n => gotoLine(n));
  ta.focus();
}

// Screen window (child process: PalaTerm.exe --watch <file>). A batch
// device's log replayed into a read-only terminal as it grows — what a Tera
// Term macro's window shows — so a device that has gone wrong is seen while
// the batch is still running. The file is polled from where the last read
// ended; the status says how long the device has been quiet. Only runs when
// Watcher is bound.
async function bootWatchWindow() {
  document.getElementById("lock").classList.add("hidden");
  document.getElementById("app").classList.add("hidden");
  document.body.style.background = "#000";
  const W = () => window.go.main.Watcher;
  const wrap = h(`<div style="position:fixed;inset:0;display:flex;flex-direction:column;background:#000;font-family:'Segoe UI',sans-serif">
    <div style="display:flex;align-items:center;gap:8px;padding:6px 12px;background:var(--bg);border-bottom:1px solid var(--border)">
      <div id="wv-name" style="color:var(--text);font-size:13px;font-weight:600;flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap"></div>
      <span id="wv-state" class="pill" style="font-size:11px"></span>
      <button class="btn sm" id="wv-color" data-tip="${esc(t("文字色・背景色を変えます（この PC のすべての画面表示窓に反映）"))}">${esc(t("色"))}</button>
      <button class="btn sm" id="wv-font-dec" data-tip="${esc(t("文字を小さく（Ctrl+-）"))}">A−</button>
      <button class="btn sm" id="wv-font-inc" data-tip="${esc(t("文字を大きく（Ctrl++）"))}">A+</button>
      <button class="btn sm" id="wv-log" data-tip="${esc(t("同じログを文字で開きます（検索・全文コピー）"))}">${esc(t("ログ表示"))}</button>
    </div>
    <div style="padding:2px 12px;background:var(--bg);color:#8b97a8;font-size:11px;border-bottom:1px solid var(--border)">${esc(t("表示のみ（キー入力は機器に送りません）。操作するときは本体の「接続」から別に接続してください"))}</div>
    <div id="wv-host" style="flex:1;min-height:0;padding:4px 0 0 6px"></div>
  </div>`);
  document.body.appendChild(wrap);

  // Its own size (palaterm_watch_font); until one is chosen here, the
  // terminal window's (wireFontZoom, app.js).
  const zoom = wireFontZoom("palaterm_watch_font", px => { term.options.fontSize = px; refit(); }, { def: 13, fallbackKey: "palaterm_term_font" });
  const term = new Terminal({
    convertEol: false, cursorBlink: false, disableStdin: true, scrollback: 10000,
    fontFamily: '"Consolas", monospace', fontSize: zoom.size,
    theme: xtermTheme(screenColors("watch")),
  });
  const fit = new (window.FitAddon.FitAddon)();
  term.loadAddon(fit);
  term.open(document.getElementById("wv-host"));
  // 表示の色: navy by default, unlike the terminal one types into.
  const applyColors = c => { term.options.theme = xtermTheme(c); document.body.style.background = c.bg; wrap.style.background = c.bg; };
  applyColors(screenColors("watch"));
  onScreenColors("watch", applyColors);
  document.getElementById("wv-color").onclick = e => openScreenColorPanel("watch", e.currentTarget, applyColors);
  const refit = () => { try { fit.fit(); } catch (e) {} };
  refit();
  window.addEventListener("resize", refit);
  zoom.buttons(document.getElementById("wv-font-inc"), document.getElementById("wv-font-dec"));
  zoom.wheel(document.getElementById("wv-host")); // Ctrl+wheel, as the terminal window
  document.getElementById("wv-log").onclick = () => W().OpenLog().catch(e => toast(t("ログを開けません") + ": " + terr(e), "err"));

  // Selection → Ctrl+C / right-click copies it (the terminal sends nothing).
  term.attachCustomKeyEventHandler(e => {
    if (e.type === "keydown" && e.ctrlKey && (e.code === "KeyC" || e.key === "c") && term.hasSelection()) { copyText(term.getSelection(), t("コピーしました")); return false; }
    return true;
  });
  ctxExtraItems = () => term.hasSelection() ? [[t("選択した文字をコピー"), () => copyText(term.getSelection(), t("コピーしました"))]] : [];
  document.addEventListener("keydown", e => {
    if (zoom.key(e)) { e.preventDefault(); return; }
    if (e.key === "Escape" && !(e.isComposing || e.keyCode === 229) && !document.getElementById("sc-pop")) W().Close();
  }, true); // capture: the terminal's own textarea would swallow the keys

  // Poll the file from where the last read ended; a full chunk means more
  // is waiting (a long log opened late), so read again at once.
  const state = document.getElementById("wv-state");
  let off = 0, lastMod = 0, named = false;
  function showState() {
    if (!lastMod) { state.textContent = ""; return; }
    const quiet = Math.max(0, Math.round((Date.now() - lastMod) / 1000));
    state.className = "pill " + (quiet < 10 ? "ok" : "");
    state.textContent = quiet < 3 ? t("出力中") : t("最後の出力から {n} 秒", { n: quiet });
  }
  async function poll() {
    let more = false;
    try {
      const c = await W().Read(off);
      if (!named) { document.getElementById("wv-name").textContent = t("画面") + ": " + c.name; document.getElementById("wv-name").dataset.tip = c.path; named = true; }
      if (c.err) { state.className = "pill"; state.textContent = terr(c.err); }
      else {
        if (c.off < off) term.reset();
        if (c.data) {
          const bin = atob(c.data), bytes = new Uint8Array(bin.length);
          for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
          term.write(bytes);
          more = bytes.length >= 512 * 1024;
        }
        off = c.off;
        lastMod = c.modUnixMs || lastMod;
        showState();
      }
    } catch (e) { }
    setTimeout(poll, more ? 0 : 300);
  }
  setInterval(showState, 1000);
  poll();
}
