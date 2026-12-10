// Device table editor (機器一覧 → 表で編集). Loaded after views.js.
//
// The scope's devices as a spreadsheet: one row per device, one column per
// CSV column (internal/csvio GridColumns), edited the way Excel is — select,
// type, Ctrl+C / Ctrl+V to and from Excel, Ctrl+D, fill handle, undo, find
// and replace. Nothing reaches the device list until 保存; until then the
// table is a draft the backend keeps in the vault (autosaved), so a lock, a
// restart or a row that will not save loses nothing. Cell values are the
// CSV's canonical English words (ssh, password, true, tunnel); the table
// shows them in the user's language and reads either back.

let GRID_MOVED = {};    // scope -> its draft is a new row order and nothing else
let GRID_COUNTS = {};   // scope -> rows its draft has not saved (badges)
let GRID_COLS = null;   // the backend's column list, fetched once
let G = null;           // the open table
const GRID_VIS_KEY = "palaterm_grid_cols";
const GRID_UNGROUPED = "__ungrouped__";
const GRID_UNDO_MAX = 100;

// ---- values ----
// The words for yes and no as internal/listimport/choices.go reads them
// (and the ticks a sheet uses: ✓ ✔ レ 済, x).
const GRID_BOOL_T = ["true", "1", "yes", "y", "on", "はい", "○", "◯", "〇", "有効", "有", "あり", "する", "使う", "enable", "enabled", "✓", "✔", "✅", "☑", "レ", "済"];
const GRID_BOOL_F = ["false", "0", "no", "n", "off", "いいえ", "×", "x", "無効", "無", "なし", "しない", "使わない", "disable", "disabled", "-", "ー", "☐"];
// The choices are built once per inventory load: the table asks for them
// for every cell it draws, and a thousand rows made that the slow part.
let gridOptCache = { inv: null, prof: null, m: {}, lbl: {} };
function gridOptions(kind) {
  if (gridOptCache.inv !== INV || gridOptCache.prof !== PROFILES) gridOptCache = { inv: INV, prof: PROFILES, m: {}, lbl: {} };
  if (!(kind in gridOptCache.m)) gridOptCache.m[kind] = gridOptionsBuild(kind);
  return gridOptCache.m[kind];
}
function gridOptLabel(kind, v) {
  const opts = gridOptions(kind);
  if (!opts) return v;
  let m = gridOptCache.lbl[kind];
  if (!m) m = gridOptCache.lbl[kind] = new Map(opts.map(o => [o.v, o.label]));
  return m.has(v) ? m.get(v) : v;
}
function gridOptionsBuild(kind) {
  switch (kind) {
    case "bool": return [{ v: "true", label: t("はい"), alias: GRID_BOOL_T }, { v: "false", label: t("いいえ"), alias: GRID_BOOL_F }];
    case "conn": return [{ v: "ssh", label: "SSH" }, { v: "telnet", label: "Telnet" }, { v: "serial", label: t("シリアル"), alias: ["シリアル"] }];
    case "hopMethod": return [{ v: "ssh", label: "SSH" }, { v: "telnet", label: "Telnet" }];
    case "auth": return [{ v: "password", label: t("パスワード"), alias: ["パスワード"] }, { v: "publickey", label: t("公開鍵"), alias: ["公開鍵", "鍵", "public key"] }];
    case "mode": return [{ v: "shell", label: t("コマンド入力"), alias: ["コマンド入力"] }, { v: "tunnel", label: t("SSHトンネル"), alias: ["SSHトンネル", "SSH トンネル", "トンネル", "ssh tunnel"] }];
    case "os": return PROFILES.map(p => ({ v: p.key, label: p.name }));
    case "set": return [{ v: "", label: t("（なし）"), alias: ["（なし）"] }].concat((INV.commandSets || []).map(s => ({ v: s.name, label: s.name })));
    case "group": return (INV.deviceGroups || []).map(g => ({ v: g.name, label: g.name }));
    case "scheme": return [{ v: "https", label: "https" }, { v: "http", label: "http" }];
    case "enc": return [{ v: "", label: "UTF-8", alias: ["utf8", "utf-8", "unicode", "既定"] }, { v: "sjis", label: "Shift_JIS", alias: ["shift_jis", "shift-jis", "shiftjis", "sjis", "cp932", "windows-31j", "ms932"] }];
    case "tint": return [{ v: "", label: t("なし"), alias: ["なし", "none"] }].concat(deviceTintKeys().map(k => ({ v: k, label: t(DEVICE_TINTS[k].name), alias: [DEVICE_TINTS[k].name] })));
  }
  return null;
}
const GRID_FREE = { text: 1, secret: 1, int: 1, group: 1 };
// gridNorm turns what was typed or pasted into the cell's stored value.
function gridNorm(col, text) {
  text = String(text ?? "");
  // A password keeps its blanks, but not the line breaks an Excel cell
  // leaves at its end; one inside it is refused at the check (sent at login
  // it would end the line there).
  if (col.kind !== "secret") text = text.replace(/\r?\n/g, " ");
  else text = text.replace(/[\r\n]+$/, "");
  // Full-width letters and digits (ＳＳＨ, ２２) read as their half-width
  // selves, as internal/listimport/choices.go reads them; a name (text) is
  // kept as typed.
  if (col.kind === "int") return text.trim().normalize("NFKC").trim();
  if (GRID_FREE[col.kind]) return col.kind === "secret" ? text : text.trim();
  const s = text.trim();
  if (s === "") return "";
  const fold = s.normalize("NFKC").trim();
  const low = s.toLowerCase();
  const opts = gridOptions(col.kind) || [];
  // The stored value first: two OS profiles may share a display name.
  for (const o of opts) if (o.v.toLowerCase() === low) return o.v;
  for (const o of opts) {
    if (o.label.toLowerCase() === low || (o.alias || []).some(a => a.toLowerCase() === low)) return o.v;
  }
  const w = fold.toLowerCase().replace(/\s+/g, "");
  if (w !== low) {
    for (const o of opts) if (o.v.toLowerCase() === w) return o.v;
    for (const o of opts) {
      if (o.label.toLowerCase() === w || (o.alias || []).some(a => a.toLowerCase() === w)) return o.v;
    }
  }
  const loose = gridNormLoose(col.kind, w);
  if (loose) return loose;
  return s; // unknown: kept as typed, and the check names the cell
}
// gridNormLoose reads the usual ways another system writes a choice, as
// choices.go does: SSH2, SSHv2 → ssh; TELNET(23) → telnet; CONSOLE, COM3 →
// serial; 公開鍵, rsa → publickey. "" when it cannot place the word.
function gridNormLoose(kind, w) {
  const has = (...words) => words.some(x => w.includes(x));
  switch (kind) {
    case "conn":
    case "hopMethod":
      // "Telnet（SSH不可）" names SSH only to rule it out: left as typed.
      if (has("不可", "なし", "disabled", "no") && (has("ssh") || has("telnet"))) return "";
      if (has("ssh")) return "ssh";
      if (has("telnet")) return "telnet";
      if (kind === "conn" && (has("serial", "console", "シリアル", "コンソール") || w.startsWith("com"))) return "serial";
      return "";
    case "auth":
      if (has("publickey", "pubkey", "公開鍵", "鍵", "key", "rsa", "ed25519", "ecdsa")) return "publickey";
      if (has("password", "passwd", "パスワード", "pass")) return "password";
      return "";
    case "scheme":
      if (has("https")) return "https";
      if (has("http")) return "http";
      return "";
    case "mode":
      if (has("tunnel", "トンネル")) return "tunnel";
      if (has("shell", "コマンド")) return "shell";
      return "";
    case "enc":
      if (has("sjis", "shift", "cp932", "31j", "ms932")) return "sjis";
      if (has("utf")) return "";
      return "";
  }
  return "";
}
// gridLabel is how a stored value shows in the table (and copies out).
function gridLabel(col, v) {
  v = v || "";
  if (col.kind === "secret") return v ? (G && G.showPw ? v : "●●●●") : "";
  if (v === "" || GRID_FREE[col.kind]) return v;
  return gridOptLabel(col.kind, v);
}
function gridCopyText(col, v) {
  if (col.kind === "secret") return G.showPw ? (v || "") : "";
  return gridLabel(col, v);
}
function gridColTitle(c) {
  return c.hop ? t("踏み台{n} {f}", { n: c.hop, f: t(c.field) }) : t(c.ja);
}
const GRID_W = {
  name: 150, group: 110, site: 100, role: 90, host: 130, conn: 80, port: 78, serialPort: 110, baud: 96,
  osType: 150, commandSet: 150, enabled: 64, useGroupCreds: 100, username: 110, password: 100, enablePassword: 110,
  authMethod: 90, keyFile: 180, keyPassphrase: 110, legacyAlgos: 90, encoding: 100, bastionMode: 120,
  Method: 80, Host: 130, Port: 78, Username: 100, Password: 100, AuthMethod: 90, KeyFile: 160, KeyPassphrase: 110, LegacyAlgos: 90, JumpCommand: 170,
};
const GRID_COLW_KEY = "palaterm_grid_colw";
let gridColWSaved = null;
function gridColW(c) {
  if (!gridColWSaved) { try { gridColWSaved = JSON.parse(localStorage.getItem(GRID_COLW_KEY) || "{}") || {}; } catch (e) { gridColWSaved = {}; } }
  return gridColWSaved[c.key] || GRID_W[c.hop ? c.key.replace(/^bastion\d/, "") : c.key] || 110;
}
function gridSetColW(key, w) {
  gridColW({ key });
  gridColWSaved[key] = Math.round(w);
  try { localStorage.setItem(GRID_COLW_KEY, JSON.stringify(gridColWSaved)); } catch (e) { }
}

function sameCells(a, b) {
  a = a || {}; b = b || {};
  for (const k in a) if ((a[k] || "") !== (b[k] || "")) return false;
  for (const k in b) if ((a[k] || "") !== (b[k] || "")) return false;
  return true;
}
let gridUidN = 0;
function gridUid() { return "n" + Date.now().toString(36) + (gridUidN++).toString(36); }
function gridScopeGroup() { return G.scope && G.scope !== GRID_UNGROUPED ? G.scope : ""; }
function gridDefaults() {
  if (G.defaults) return G.defaults;
  const os = (PROFILES.find(p => p.key === "cisco-ios") || PROFILES[0] || {}).key || "";
  return (G.defaults = Object.freeze({ group: gridScopeGroup(), conn: "ssh", enabled: "true", authMethod: "password", osType: os }));
}
// A new row starts empty, the way a spreadsheet's rows are; the defaults
// (the table's group, SSH, enabled …) go in when something is first typed
// or pasted into it (gridApplyDefaults). cells given here count as typed.
function gridNewRow(cells) {
  const r = { uid: gridUid(), id: "", base: null, cells: { ...(cells || {}) } };
  if (cells) { r.cells = { ...gridDefaults(), ...cells }; r.init = true; }
  return r;
}
function gridApplyDefaults() {
  const d = gridDefaults();
  G.rows.forEach(r => {
    if (r.id || r.init || !Object.values(r.cells).some(v => v)) return;
    for (const k in d) if (!r.cells[k]) r.cells[k] = d[k];
    r.init = true;
  });
}
// A new row nobody typed into (the empty rows under the table, an inserted
// row left empty, or one whose values were all cleared) is not saved.
function gridIsBlank(r) {
  if (r.id) return false;
  const d = gridDefaults();
  return Object.keys(r.cells).every(k => !r.cells[k] || (r.init && r.cells[k] === (d[k] || "")));
}
// The table always ends in GRID_PAD empty rows to type or paste into, as a
// sheet does; they are topped up after every change and never saved.
const GRID_PAD = 20;
function gridPad() {
  let n = 0;
  for (let i = G.rows.length - 1; i >= 0 && gridIsBlank(G.rows[i]); i--) n++;
  for (; n < GRID_PAD; n++) G.rows.push(gridNewRow());
}
function gridDirty(r) { return !gridIsBlank(r) && (!r.id || !sameCells(r.base, r.cells)); }
function gridChangeCount() { return G ? G.rows.filter(gridDirty).length + G.deleted.length : 0; }
function gridPayloadRows() { return G.rows.filter(r => !gridIsBlank(r)); }
// gridMoved: the stored devices' rows stand in another order than the one
// the table read them in (G.order0) — rows moved with Alt+↑↓ or
// 「この並び順で確定」. The order alone is saved too.
function gridMoved() {
  if (!G || !G.order0) return false;
  const now = G.rows.filter(r => r.id).map(r => r.id);
  const here = new Set(now), known = new Set(G.order0);
  const was = G.order0.filter(id => here.has(id));
  const cur = now.filter(id => known.has(id));
  return cur.some((id, i) => id !== was[i]);
}
function gridUnsaved() { return gridChangeCount() > 0 || gridMoved(); }

// ---- badges ----
async function loadGridCounts() {
  try { GRID_COUNTS = (await App().GridDraftCounts()) || {}; } catch (e) { GRID_COUNTS = {}; }
  GRID_MOVED = {};
  try { ((await App().GridDraftOrders()) || []).forEach(s => { GRID_MOVED[s] = true; }); } catch (e) { }
}
function gridScopeOf(group) { return group === DEV_UNGROUPED ? GRID_UNGROUPED : (group || ""); }
function gridDraftBadge(scope, small) {
  const n = GRID_COUNTS[scope || ""];
  // A draft of nothing but a new row order has no rows to count.
  if (!n && !GRID_MOVED[scope || ""]) return "";
  return `<span class="badge grid-draft" data-grid-open="${esc(scope || "")}" style="${small ? "font-size:10px;padding:2px 7px" : ""}" data-tip="${esc(t("機器一覧の「表で編集」で保存するまで、一括実行や接続は保存済みの内容で行います。クリックで表を開きます"))}">${esc(n ? t("下書き {n} 行（未反映）", { n }) : t("下書き 並び順（未反映）"))}</span>`;
}
function wireGridBadges(root) {
  root.querySelectorAll("[data-grid-open]").forEach(b => b.onclick = e => {
    e.stopPropagation();
    const scope = b.dataset.gridOpen;
    switchTab("devices");
    openGrid(scope);
  });
}

// ---- open / close ----
async function openGrid(scope) {
  // Another scope's table open (a draft badge clicked): its cell being typed
  // in and its pending draft are kept first.
  if (G) await gridBeforeLeave();
  if (!GRID_COLS) GRID_COLS = await App().GridColumns();
  const fresh = await App().GridRows(scope);
  const draft = await App().GetGridDraft(scope);
  let rows = fresh, deleted = [], restored = 0;
  if (draft) {
    // Rows the draft changed stay as the draft has them (a device changed
    // elsewhere meanwhile is asked about at 保存); unchanged rows are read
    // anew, and devices added elsewhere since join at the end.
    const byId = new Map(fresh.map(r => [r.id, r]));
    const seen = new Set();
    rows = [];
    for (const r of draft.rows || []) {
      if (!r.id) { rows.push(r); restored++; continue; }
      seen.add(r.id);
      if (!sameCells(r.base, r.cells)) { rows.push(r); restored++; }
      else if (byId.has(r.id)) rows.push(byId.get(r.id));
    }
    deleted = (draft.deleted || []).filter(d => { seen.add(d.id); return byId.has(d.id); });
    restored += deleted.length;
    fresh.forEach(r => { if (!seen.has(r.id)) rows.push(r); });
    // Rows were not moved in the draft: the devices stand as they are
    // stored now (their order may have been changed elsewhere since), each
    // in a slot of theirs, the new rows staying where they are. The table
    // then opens with no order to save. A draft from before v1.10.14 (no
    // "ordered") may hold moves made before "moved" was kept: its order
    // stays (review 2026-12-10 B).
    if (!draft.moved && draft.ordered) {
      const at = new Map(fresh.map((r, i) => [r.id, i]));
      const stored = rows.filter(r => r.id && at.has(r.id)).sort((a, b) => at.get(a.id) - at.get(b.id));
      let k = 0;
      rows = rows.map(r => (r.id && at.has(r.id) ? stored[k++] : r));
    }
  }
  G = {
    scope, cols: GRID_COLS, rows, deleted,
    sel: { ar: 0, ac: 0, fr: 0, fc: 0 }, edit: null, undo: [], redo: [], showPw: false,
    errors: {}, conflicts: {}, sort: { key: "", dir: 1 }, filter: "", colFilter: {}, view: [], vc: [], clip: null,
    savedAt: draft && draft.saved ? new Date(draft.saved) : null, saveT: null, chkT: null, mounted: false,
    order0: fresh.map(r => r.id),
  };
  G.vis = gridLoadVis();
  gridPad();
  deviceView = { mode: "grid", group: scope === GRID_UNGROUPED ? DEV_UNGROUPED : (scope || null) };
  renderGrid(true);
  if (restored) toast(t("下書きを復元しました（{n} 行）", { n: restored }), "ok");
  else if (gridMoved()) toast(t("下書きを復元しました（並び順）"), "ok");
  gridScheduleCheck(0);
}

function gridLoadVis() {
  let saved = null;
  try { saved = JSON.parse(localStorage.getItem(GRID_VIS_KEY) || "null"); } catch (e) { }
  const vis = Array.isArray(saved) && saved.length ? new Set(["name", ...saved]) : new Set(G.cols.filter(c => !c.hop).map(c => c.key));
  // A jump host's columns come out while any device here has that hop
  // (a second hop read in by 外部一覧の変換 sat hidden with nothing to say
  // so), unless all of them were hidden by hand: "-hop2" in the saved list
  // (列の表示… and the header menu put it there). Some of them hidden by
  // hand is left as it is.
  for (const n of gridHopsUsed()) {
    if (vis.has("-hop" + n) || G.cols.some(c => c.hop === n && vis.has(c.key))) continue;
    G.cols.filter(c => c.hop === n).forEach(c => vis.add(c.key));
  }
  return vis;
}
// gridHopsUsed: the jump host numbers any device of the table has.
function gridHopsUsed() {
  const out = [];
  for (let n = 1; G.cols.some(c => c.hop === n); n++) if (G.rows.some(r => r.cells["bastion" + n + "Host"])) out.push(n);
  return out;
}
// gridOnScreen: the table is open and its tab showing. Keys and focus go to
// it only then (a hidden table took typing after a dialog closed elsewhere).
function gridOnScreen() {
  const tab = document.getElementById("tab-devices");
  return !!(G && G.mounted && document.getElementById("g-wrap") && tab && tab.classList.contains("active") && $("#modal-overlay").classList.contains("hidden"));
}
function gridSaveVis() { try { localStorage.setItem(GRID_VIS_KEY, JSON.stringify([...G.vis])); } catch (e) { } }

// gridBeforeLeave writes the draft now (before a lock or quit reloads the page).
async function gridBeforeLeave() {
  if (!G) return;
  if (G.edit) gridCommitEdit();
  if (G.saveT || gridUnsaved()) await gridSaveDraft();
}

function uiChoice({ title, message, buttons }) {
  return new Promise(resolve => {
    const node = h(`<div>
      <h3>${esc(title)}</h3>
      <div style="font-size:14px;line-height:1.8;margin:4px 0 10px">${message}</div>
      <div class="modal-actions" style="flex-wrap:wrap">${buttons.map(b => `<button class="btn ${b.cls || ""}" data-choice="${esc(b.id)}"${b.esc ? " data-esc=\"1\"" : ""}>${esc(b.label)}</button>`).join("")}</div>
    </div>`);
    openModal(node, "mid");
    node.querySelectorAll("[data-choice]").forEach(b => b.onclick = () => { closeModal(); resolve(b.dataset.choice); });
  });
}

async function gridClose() {
  if (G.busy) { toast(t("保存中です。終わるまでお待ちください"), "err"); return; }
  if (G.edit) gridCommitEdit();
  await gridSaveDraft();
  const n = gridChangeCount();
  if (n || gridMoved()) {
    const c = await uiChoice({
      title: t("表の編集を終える"),
      message: esc(n ? t("保存していない変更が {n} 行あります。下書きは残しておき、あとで「表で編集」から続けられます。", { n }) : t("並び順の変更を保存していません。下書きは残しておき、あとで「表で編集」から続けられます。")),
      buttons: [{ id: "cancel", label: t("キャンセル") }, { id: "discard", label: t("下書きを破棄して閉じる"), cls: "danger" }, { id: "keep", label: t("下書きを残して閉じる"), cls: "primary" }],
    });
    if (c !== "keep" && c !== "discard") return;
    if (c === "discard") await App().DiscardGridDraft(G.scope);
  }
  const group = deviceView.group;
  G = null;
  deviceView = { mode: "list", group };
  await loadGridCounts();
  await refreshInventory();
}

// ---- render ----
function gridView() {
  G.vc = G.cols.filter(c => G.vis.has(c.key));
  let idx = G.rows.map((_, i) => i);
  if (G.hidden) idx = idx.filter(i => !G.hidden.has(G.rows[i].uid));
  if (G.sort.key) {
    // The order is fixed when sorting is chosen (gridResort), as the filter
    // is: a row edited afterwards stays where it is, so Enter / Tab go on in
    // the same row instead of following it to its new place. Rows filled in
    // since (the empty rows at the bottom, a paste past the end) follow the
    // sorted ones in table order, so they stay where they were typed. The
    // rows empty when sorting was chosen have no rank (gridResort) and so
    // stand at the bottom; a row emptied or filled in afterwards does not
    // move either — the cursor is held by position (G.sel), and a row that
    // moved under it sent the next keystroke into another row. Inserting
    // rows in the middle waits until the sort is kept or cleared
    // (gridNotSorted).
    if (!G.sortRank) gridResort();
    const big = G.sortRank.size;
    const rank = i => { const x = G.sortRank.get(G.rows[i].uid); return x !== undefined ? x : big + i; };
    idx.sort((a, b) => rank(a) - rank(b));
  }
  G.view = idx;
}

// gridRefilter applies the filters (the text box and the headers' value
// lists) once, as Excel does: the rows that do not match are hidden, and a
// row edited or added afterwards stays in sight until the filter changes —
// a row being typed into must not vanish.
function gridResort() {
  G.sortRank = null;
  if (!G.sort.key) return;
  const col = G.cols.find(c => c.key === G.sort.key);
  const order = G.rows.map((r, i) => i).filter(i => !gridIsBlank(G.rows[i]));
  order.sort((a, b) => G.sort.dir * gridLabel(col, G.rows[a].cells[col.key]).localeCompare(gridLabel(col, G.rows[b].cells[col.key]), undefined, { numeric: true }) || a - b);
  G.sortRank = new Map(order.map((i, n) => [G.rows[i].uid, n]));
}
// gridKeepSel runs fn — which may change which rows and columns are shown
// and in what order — and brings the selection along (G.sel holds view
// indexes): the cell cursor follows its row by UID and its column by key. A
// range stays a range only while it still covers exactly the same rows in
// the same order (パスワードを表示, a column shown or hidden); otherwise it
// folds to its anchor cell — after a sort its two ends land far apart, and
// the rows between them would be rows the user never selected (a Delete
// then cleared them). An end whose row or column is gone folds to the
// other end; with both gone the cursor stays where gridClampSel puts it.
function gridKeepSel(fn) {
  const s = G.sel;
  const uidAt = r => (G.view[r] != null && G.rows[G.view[r]]) ? G.rows[G.view[r]].uid : null;
  const keyAt = c => G.vc[c] ? G.vc[c].key : null;
  const ua = uidAt(s.ar), uf = uidAt(s.fr), ka = keyAt(s.ac), kf = keyAt(s.fc);
  const lo = Math.min(s.ar, s.fr), hi = Math.max(s.ar, s.fr);
  const between = G.view.slice(lo, hi + 1).map(i => G.rows[i].uid);
  fn();
  const at = uid => uid == null ? -1 : G.view.findIndex(i => G.rows[i].uid === uid);
  const na = at(ua), nf = at(uf);
  const nlo = Math.min(na, nf), nhi = Math.max(na, nf);
  const same = na >= 0 && nf >= 0 && nhi - nlo === hi - lo && G.view.slice(nlo, nhi + 1).every((i, k) => G.rows[i].uid === between[k]);
  if (same) { s.ar = na; s.fr = nf; }
  else if (na >= 0) s.ar = s.fr = na;
  else if (nf >= 0) s.ar = s.fr = nf;
  else s.fr = s.ar;
  const col = key => key == null ? -1 : G.vc.findIndex(c => c.key === key);
  const nac = col(ka), nfc = col(kf);
  if (nac >= 0 && nfc >= 0) { s.ac = nac; s.fc = nfc; }
  else if (nac >= 0) s.ac = s.fc = nac;
  else if (nfc >= 0) s.ac = s.fc = nfc;
  gridClampSel();
}
// gridRedrawRows draws the rows again after what they show or which of them
// match changed (the filter box, パスワードを表示): the grid's frame — and so
// its scroll offset — stays, and the selection follows its rows
// (gridKeepSel).
function gridRedrawRows() {
  gridKeepSel(() => { gridRefilter(); gridView(); });
  gridRenderBody();
}
// gridHeadHTML is the table's column widths and header row (the sort and
// filter marks on each column).
function gridHeadHTML() {
  return `<colgroup><col style="width:46px">${G.vc.map(c => `<col style="width:${gridColW(c)}px">`).join("")}</colgroup>
        <thead><tr><th class="g-corner g-rh" data-tip="${esc(t("すべて選択"))}"></th>${G.vc.map((c, ci) => `<th data-c="${ci}" class="${ci === 0 && c.key === "name" ? "g-stick" : ""}" data-tip="${esc(gridColTitle(c))}"><button class="g-hmenu${G.colFilter[c.key] || G.sort.key === c.key ? " on" : ""}" type="button" data-hmenu="${esc(c.key)}" tabindex="-1" data-tip="${esc(t("並べ替え・絞り込み"))}">${G.sort.key === c.key ? (G.sort.dir > 0 ? "▲" : "▼") : ""}${G.colFilter[c.key] ? "⏷" : "▾"}</button>${esc(gridColTitle(c))}<span class="g-rz" data-rz="${ci}" data-tip="${esc(t("ドラッグで列幅を変更（ダブルクリックで内容に合わせる）"))}"></span></th>`).join("")}</tr></thead>`;
}
// gridRedrawTable draws the table anew — columns, widths, header marks and
// rows — inside the same frame, so the scroll offset stays (a sort, a
// column filter, 解除, a column shown or hidden). Rebuilding the whole grid
// for these sent the table back to the top. The selection follows its rows
// and columns (gridKeepSel). With focus, keys go back to the table (a link
// was just clicked), as the full rebuild used to arrange; the 列の表示
// dialog redraws on every check box and must keep the focus for itself.
function gridRedrawTable(focus) {
  const table = document.getElementById("g-table");
  if (!table) return;
  gridKeepSel(() => {
    G.vc = G.cols.filter(c => G.vis.has(c.key));
    table.innerHTML = gridHeadHTML() + '<tbody id="g-body"></tbody>';
    G.rendered = null;
    gridWireHead(table);
    gridRefilter();
    gridView();
  });
  gridRenderBody();
  if (focus) G.wrap.focus({ preventScroll: true });
}
// gridClearSort takes the sort off: the key and the order fixed from it.
function gridClearSort() {
  G.sort = { key: "", dir: 1 };
  G.sortRank = null;
}
function gridWireHead(root) {
  root.querySelectorAll(".g-hmenu").forEach(b => b.onclick = e => { e.stopPropagation(); gridHeaderMenu(b.dataset.hmenu, b); });
}
function gridRefilter() {
  const f = (G.filter || "").toLowerCase();
  const cols = Object.entries(G.colFilter).map(([k, set]) => [G.cols.find(c => c.key === k), set]).filter(([c]) => c);
  if (!f && !cols.length) { G.hidden = null; return; }
  G.vc = G.cols.filter(c => G.vis.has(c.key));
  G.hidden = new Set(G.rows.filter(r => !gridIsBlank(r) && (
    (f && !G.vc.some(c => gridLabel(c, r.cells[c.key]).toLowerCase().includes(f))) ||
    cols.some(([c, set]) => !set.has(gridLabel(c, r.cells[c.key])))
  )).map(r => r.uid));
}

function renderGrid(force) {
  const root = document.getElementById("tab-devices");
  if (!G) {
    // While the table loads, the way back is already there; a load that
    // fails (a vault the backend cannot read now) goes back to the list
    // with the reason, instead of retrying into the same failure on every
    // visit to the tab.
    const group = deviceView.group;
    root.innerHTML = `<div class="page-head"><div class="row-inline" style="gap:12px"><button class="btn sm" id="back-choose">${esc(t("← 対象選択"))}</button>
      <div><div class="page-title">${esc(t("表で編集"))}</div></div></div></div><div class="empty">${esc(t("読み込み中…"))}</div>`;
    root.querySelector("#back-choose").onclick = () => { deviceView = { mode: "select", group: null }; renderDevices(); };
    openGrid(gridScopeOf(group)).catch(e => {
      toast(t("表を開けません") + ": " + terr(e), "err");
      if (deviceView.mode === "grid") { deviceView = { mode: "list", group }; renderDevices(); }
    });
    return;
  }
  // Redrawn only when asked: a refresh from elsewhere (an inventory reload)
  // must not throw away a cell being typed into.
  if (!force && G.mounted && document.getElementById("g-wrap")) return;
  gridView();
  const scopeLabel = G.scope === GRID_UNGROUPED ? t("（グループ未設定）") : G.scope ? t("グループ「{g}」", { g: G.scope }) : t("全機器");
  root.innerHTML = `
    <div class="page-head">
      <div class="row-inline" style="gap:12px">
        <button class="btn g-close" id="g-close">${esc(t("← 表の編集を終える"))}</button>
        <div><div class="page-title">${esc(t("表で編集"))} <span class="muted" style="font-size:14px;font-weight:400">/ ${esc(scopeLabel)}</span></div>
          <div class="page-sub" id="g-status"></div></div>
      </div>
      <div class="row-inline" style="flex-wrap:wrap;gap:6px">
        <button class="btn sm" id="g-undo" data-tip="Ctrl+Z">${esc(t("元に戻す"))}</button>
        <button class="btn sm" id="g-redo" data-tip="Ctrl+Y">${esc(t("やり直す"))}</button>
        <button class="btn sm" id="g-find" data-tip="${esc(t("Ctrl+F で検索、Ctrl+H で置換"))}">${esc(t("検索・置換"))}</button>
        <button class="btn sm" id="g-cols">${esc(t("列の表示…"))}</button>
        <button class="btn sm" id="g-pw">${esc(G.showPw ? t("パスワードを隠す") : t("パスワードを表示"))}</button>
        <button class="btn sm danger" id="g-discard">${esc(t("下書きを破棄"))}</button>
        <button class="btn primary" id="g-save" data-tip="Ctrl+S">${esc(t("保存"))}</button>
        <button class="btn g-close" id="g-close2" data-tip="${esc(t("機器一覧に戻ります。保存していない変更は下書きとして残せます"))}">${esc(t("表の編集を終える"))}</button>
      </div>
    </div>
    <div class="row-inline g-tools" style="gap:6px;margin-bottom:6px;flex-wrap:wrap">
      <input id="g-filter" class="btn" style="width:220px;text-align:left;cursor:text" placeholder="${esc(t("絞り込み（表示中の列）"))}" value="${esc(G.filter)}">
      <span class="g-sep"></span>
      <button class="btn sm" id="g-ins-above" data-tip="Ctrl+Shift++">${esc(t("上に行を挿入"))}</button>
      <button class="btn sm" id="g-ins-below">${esc(t("下に行を挿入"))}</button>
      <button class="btn sm" id="g-copyrows" data-tip="${esc(t("選んだ行をまるごとコピーします（隠している列も含む）。「コピーした行を挿入」や Excel に貼れます"))}">${esc(t("行をコピー"))}</button>
      <button class="btn sm" id="g-pasterows" data-tip="${esc(t("コピーした行（Excel からの行も可）を、選んでいる行の上に挿入します。Shift+クリックで下に挿入"))}">${esc(t("コピーした行を挿入"))}</button>
      <button class="btn sm" id="g-duprows" data-tip="${esc(t("選んだ行のすぐ下に複製を作ります（機器名には _2 などが付きます）"))}">${esc(t("行を複製"))}</button>
      <button class="btn sm" id="g-up" data-tip="Alt+↑">${esc(t("↑ 上へ移動"))}</button>
      <button class="btn sm" id="g-down" data-tip="Alt+↓">${esc(t("↓ 下へ移動"))}</button>
      <button class="btn sm danger" id="g-delrows" data-tip="Ctrl+－">${esc(t("行を削除"))}</button>
      <button class="btn sm" id="g-addrow">${esc(t("＋ 末尾に行を追加"))}</button>
    </div>
    <div class="row-inline" style="gap:12px;margin-bottom:8px;flex-wrap:wrap">
      <span class="muted" style="font-size:12px">${esc(t("Excel と同じ操作（Ctrl+C / Ctrl+V・Ctrl+D・■ で連番）"))}${hintI(t("Ctrl+C / Ctrl+V で Excel と相互にコピー・貼り付け ／ Ctrl+D 上の値を下へ ／ 右下の ■ をドラッグで連番（ダブルクリックで最後の行まで） ／ 見出しの ▾ で並べ替え・絞り込み ／ 行番号の左の ＋ でその下に行を挿入").replace(/ ／ /g, "\n"))}</span>
      <span class="muted" id="g-selinfo" style="font-size:12px;margin-left:auto"></span>
    </div>
    <div id="g-findbar" class="g-findbar hidden"></div>
    <div class="grid-wrap" id="g-wrap" tabindex="0">
      <table class="grid" id="g-table">
        ${gridHeadHTML()}
        <tbody id="g-body"></tbody>
      </table>
      <div class="g-fill hidden" id="g-fill" data-tip="${esc(t("ドラッグで連番・コピー（Ctrl を押しながらで連番とコピーを入れ替え）。ダブルクリックで最後の行まで"))}"></div>
      <div class="g-clip hidden" id="g-clip"></div>
      <button class="g-dd hidden" id="g-dd" type="button" tabindex="-1" data-tip="${esc(t("一覧から選ぶ（ダブルクリック・Space・F4 でも開きます。複数のセルを選んでいればまとめて入ります）"))}">▼</button>
      <div class="g-list hidden" id="g-list" tabindex="-1"></div>
    </div>
    <datalist id="g-dl"></datalist>`;
  G.mounted = true;
  G.rendered = null;
  G.wrap = document.getElementById("g-wrap");
  gridWire(root);
  gridRenderBody();
  gridFit();
  G.wrap.focus({ preventScroll: true });
}

// gridFit caps the table at the window's bottom edge from where its top
// is (as fitPanels, app.js, does for the lists): a fixed allowance for
// what is above it left the last rows under the window's edge when the
// status line wrapped or the find bar was open.
function gridFit() {
  const w = G && G.mounted && document.getElementById("g-wrap");
  if (!w) return;
  const z = uiZoom(), sc = w.closest(".content");
  const top = w.getBoundingClientRect().top + (sc ? sc.scrollTop * z : 0);
  const h = Math.max(160, Math.floor((window.innerHeight - top) / z - 24));
  if (w.style.maxHeight !== h + "px") { w.style.maxHeight = h + "px"; gridPaintSel(); }
}
// What is above the table changes height (the find bar opens, the status
// line wraps): the tab's height changes with it, so the table is sized
// again. Sizing it never changes the tab a second time, so this settles.
{
  let gridFitQueued = false;
  const obs = new ResizeObserver(() => {
    if (gridFitQueued) return;
    gridFitQueued = true;
    requestAnimationFrame(() => { gridFitQueued = false; gridFit(); });
  });
  const tab = document.getElementById("tab-devices");
  if (tab) obs.observe(tab);
}

// gridRenderBody draws the rows. With the same rows in the same order and
// the same columns as last time, only the rows whose HTML changed are
// replaced: an edit to one cell of a thousand-row table redraws one row.
function gridRenderBody() {
  const body = document.getElementById("g-body");
  if (!body) return;
  const vc = G.vc;
  const tipNew = t("新しい行（まだ保存していません）"), tipChg = t("変更した行（まだ保存していません）");
  const tipConf = t("他の画面で変更されています（保存のときにどちらを残すか選べます）"), tipIns = esc(t("この行の下に行を挿入")), markNew = t("新");
  const rowsHtml = G.view.map((ri, r) => {
    const row = G.rows[ri];
    const e = G.errors[row.uid] || {};
    const conf = G.conflicts[row.uid];
    const blank = gridIsBlank(row);
    const mark = blank ? "" : !row.id ? markNew : !sameCells(row.base, row.cells) ? "●" : "";
    const tip = conf ? tipConf : blank ? "" : !row.id ? tipNew : mark ? tipChg : "";
    let tr = `<tr class="${blank ? "g-blank" : !row.id ? "g-new" : ""}${conf ? " g-conf" : ""}"><th class="g-rh" data-r="${r}" ${tip ? `data-tip="${esc(tip)}"` : ""}><button class="g-ins" type="button" data-ins="${r}" tabindex="-1" data-tip="${tipIns}">＋</button>${mark ? `<span class="g-mark${!row.id ? " new" : ""}">${esc(mark)}</span>` : ""}${r + 1}</th>`;
    vc.forEach((c, ci) => {
      const v = row.cells[c.key] || "";
      const b = row.base ? (row.base[c.key] || "") : null;
      const cls = [];
      if (ci === 0 && c.key === "name") cls.push("g-stick");
      if (b === null ? v !== "" && !blank : v !== b) cls.push("chg");
      if (e[c.key]) cls.push("err");
      tr += `<td data-r="${r}" data-c="${ci}" class="${cls.join(" ")}"${e[c.key] ? ` data-tip="${esc(e[c.key])}"` : ""}>${esc(gridLabel(c, v))}</td>`;
    });
    return tr + "</tr>";
  });
  const sig = G.view.map(i => G.rows[i].uid).join(",") + "|" + vc.map(c => c.key).join(",");
  const prev = G.rendered;
  if (prev && prev.sig === sig && body.rows.length === rowsHtml.length && rowsHtml.length) {
    rowsHtml.forEach((hh, r) => { if (hh !== prev.rows[r]) body.rows[r].outerHTML = hh; });
  } else {
    body.innerHTML = rowsHtml.join("") || `<tr><td colspan="${vc.length + 1}" class="empty">${esc(G.filter ? t("絞り込みに一致する行がありません") : t("行がありません。「＋ 末尾に行を追加」か、Excel からの貼り付けで追加できます"))}</td></tr>`;
  }
  G.rendered = { sig, rows: rowsHtml };
  G.tds = G.view.length ? [...body.rows].map(tr => [...tr.cells].slice(1)) : [];
  G.painted = [];
  gridPaintSel();
  gridStatus();
}

function gridStatus() {
  const el = document.getElementById("g-status");
  if (!el) return;
  const added = G.rows.filter(r => !r.id && !gridIsBlank(r)).length;
  const changed = G.rows.filter(r => r.id && !sameCells(r.base, r.cells)).length;
  const errs = Object.keys(G.errors).length;
  const parts = [esc(t("全 {n} 行", { n: G.rows.filter(r => !gridIsBlank(r)).length }))];
  if (changed) parts.push(esc(t("変更 {n} 行", { n: changed })));
  if (added) parts.push(esc(t("追加 {n} 行", { n: added })));
  if (G.deleted.length) parts.push(esc(t("削除 {n} 行", { n: G.deleted.length })));
  if (errs) parts.push(`<span style="color:var(--err)">${esc(t("エラー {n} 行", { n: errs }))}</span>`);
  if (Object.keys(G.conflicts).length) parts.push(`<span style="color:var(--warn)">${esc(t("他の画面と競合 {n} 行", { n: Object.keys(G.conflicts).length }))}</span>`);
  if (G.sort.key || G.filter || Object.keys(G.colFilter).length) parts.push(esc(t("並べ替え・絞り込みは表示だけ（保存される順番は変わりません）")) + (G.sort.key ? ` <a href="#" class="link" id="g-sortfix">${esc(t("この並び順で確定"))}</a>` : "") + ` <a href="#" class="link" id="g-viewreset">${esc(t("解除"))}</a>`);
  if (G.busy) parts.push(`<b style="color:var(--accent)">${esc(t("保存中…"))}</b>`);
  if (G.trouble) Object.values(G.trouble).forEach(m => parts.push(`<span style="color:var(--err)">${esc(m)}</span>`));
  if (gridMoved()) parts.push(esc(t("並び順を変更（未保存）")));
  if (gridUnsaved()) parts.push(esc(G.savedAt ? t("下書きを自動保存 {t}", { t: G.savedAt.toTimeString().slice(0, 8) }) : t("下書きは自動保存されます")));
  else parts.push(esc(t("未保存の変更はありません")));
  el.innerHTML = parts.join(t(" ・ "));
  const fix = document.getElementById("g-sortfix");
  if (fix) fix.onclick = e => { e.preventDefault(); gridSortFix(); };
  const vr = document.getElementById("g-viewreset");
  if (vr) vr.onclick = e => {
    e.preventDefault();
    gridClearSort(); G.colFilter = {}; G.filter = "";
    const f = document.getElementById("g-filter");
    if (f) f.value = "";
    gridRedrawTable(true);
  };
  const u = document.getElementById("g-undo"), rd = document.getElementById("g-redo");
  if (u) u.disabled = !G.undo.length;
  if (rd) rd.disabled = !G.redo.length;
}

// ---- selection ----
function gridRange() {
  const s = G.sel;
  return { r0: Math.min(s.ar, s.fr), r1: Math.max(s.ar, s.fr), c0: Math.min(s.ac, s.fc), c1: Math.max(s.ac, s.fc) };
}
function gridClampSel() {
  const R = Math.max(0, G.view.length - 1), C = Math.max(0, G.vc.length - 1);
  const s = G.sel;
  s.ar = Math.min(Math.max(0, s.ar), R); s.fr = Math.min(Math.max(0, s.fr), R);
  s.ac = Math.min(Math.max(0, s.ac), C); s.fc = Math.min(Math.max(0, s.fc), C);
}
// A cell's box in the table's own pixels (what left / top / width of a
// thing laid over the table take): getBoundingClientRect is in window
// pixels, which differ by the page zoom (app.js uiZoom), and is measured
// from the table's outer edge, outside its 1px border. Over a zoomed page
// the copy frame, the fill handle and the ▼ drifted off their cells.
function gridBox(el) {
  const w = G.wrap, z = uiZoom(), wr = w.getBoundingClientRect(), r = el.getBoundingClientRect();
  const x = (r.left - wr.left) / z - w.clientLeft + w.scrollLeft;
  const y = (r.top - wr.top) / z - w.clientTop + w.scrollTop;
  return { left: x, top: y, right: x + r.width / z, bottom: y + r.height / z, width: r.width / z, height: r.height / z };
}
function gridPaintSel(fillTo) {
  (G.painted || []).forEach(td => td.classList.remove("in", "cur", "fillp"));
  document.querySelectorAll("#g-table th.hl").forEach(th => th.classList.remove("hl"));
  G.painted = [];
  const fill = document.getElementById("g-fill");
  if (!G.view.length || !G.tds.length) { if (fill) fill.classList.add("hidden"); return; }
  gridClampSel();
  const g = gridRange();
  for (let r = g.r0; r <= g.r1; r++) for (let c = g.c0; c <= g.c1; c++) {
    const td = G.tds[r] && G.tds[r][c];
    if (td) { td.classList.add("in"); G.painted.push(td); }
  }
  if (fillTo) {
    for (let r = fillTo.r0; r <= fillTo.r1; r++) for (let c = fillTo.c0; c <= fillTo.c1; c++) {
      const td = G.tds[r] && G.tds[r][c];
      if (td && !td.classList.contains("in")) { td.classList.add("fillp"); G.painted.push(td); }
    }
  }
  const cur = G.tds[G.sel.fr] && G.tds[G.sel.fr][G.sel.fc];
  if (cur) { cur.classList.add("cur"); G.painted.push(cur); }
  const head = document.querySelectorAll("#g-table thead th[data-c]");
  for (let c = g.c0; c <= g.c1; c++) if (head[c]) head[c].classList.add("hl");
  const rhs = document.querySelectorAll("#g-body th.g-rh");
  for (let r = g.r0; r <= g.r1; r++) if (rhs[r]) rhs[r].classList.add("hl");
  const info = document.getElementById("g-selinfo");
  if (info) {
    const nr = g.r1 - g.r0 + 1, nc = g.c1 - g.c0 + 1;
    info.textContent = nr * nc > 1 ? t("選択: {r} 行 × {c} 列", { r: nr, c: nc }) : "";
  }
  gridPaintClip();
  // The fill handle sits on the bottom-right corner of the selection.
  const corner = G.tds[g.r1] && G.tds[g.r1][g.c1];
  if (fill && corner && !G.edit) {
    const cb = gridBox(corner);
    // Inside the cell's corner: hanging over its edge, the handle of the
    // last row sat under the table's horizontal scrollbar and could not be
    // grabbed.
    fill.style.left = (cb.right - 10) + "px";
    fill.style.top = (cb.bottom - 10) + "px";
    fill.classList.remove("hidden");
  } else if (fill) fill.classList.add("hidden");
  // The ▼ of a column with choices sits at the right end of the current cell.
  const dd = document.getElementById("g-dd");
  const ccol = G.vc[G.sel.fc];
  if (dd && cur && !G.edit && gridChoices(ccol)) {
    const cb = gridBox(cur);
    dd.style.left = (cb.right - 20) + "px";
    dd.style.top = (cb.top + 1) + "px";
    dd.style.height = Math.max(cb.height - 2, 16) + "px";
    dd.classList.remove("hidden");
  } else if (dd) dd.classList.add("hidden");
}

// ---- choice list (▼): pick a column's value from a list, as Excel's
// data-validation dropdown. Applies to every selected cell of a column with
// the same choices, so a whole block of rows is set in one pick. ----
// (group is free text — a new group's name is typed — so it keeps the
// suggestions of the text editor instead.)
function gridChoices(col) {
  if (!col || col.kind === "secret" || col.kind === "text" || col.kind === "int" || col.kind === "group") return null;
  const opts = gridOptions(col.kind);
  return opts && opts.length ? opts : null;
}
function gridOpenList() {
  if (G.edit || G.busy || !G.view.length) return;
  const col = G.vc[G.sel.fc], row = gridRowAt(G.sel.fr), td = G.tds[G.sel.fr] && G.tds[G.sel.fr][G.sel.fc];
  const opts = gridChoices(col);
  const list = document.getElementById("g-list");
  if (!opts || !row || !td || !list) return;
  gridEnsureVisible(G.sel.fr, G.sel.fc);
  const cur = row.cells[col.key] || "";
  // Two choices with one label (two OS profiles named alike) are told
  // apart by their keys.
  const n = new Map();
  opts.forEach(o => n.set(o.label, (n.get(o.label) || 0) + 1));
  list.innerHTML = opts.map((o, i) => `<div class="g-opt${o.v === cur ? " on" : ""}" data-i="${i}">${esc(o.label)}${n.get(o.label) > 1 ? ` <span class="muted">(${esc(o.v)})</span>` : ""}</div>`).join("");
  const cb = gridBox(td), w = G.wrap;
  list.style.left = cb.left + "px";
  list.style.minWidth = Math.max(cb.width, 160) + "px";
  list.classList.remove("hidden");
  // Below the cell, or above it when the table has no room left below.
  const above = cb.top - w.scrollTop, below = w.clientHeight - (cb.bottom - w.scrollTop), h = Math.min(list.scrollHeight, 280);
  list.style.top = (below < h + 8 && above > below ? cb.top - h - 2 : cb.bottom + 1) + "px";
  G.list = { opts, i: Math.max(0, opts.findIndex(o => o.v === cur)), kind: col.kind };
  gridListHL();
  list.focus({ preventScroll: true });
}
function gridListHL() {
  const list = document.getElementById("g-list");
  list.querySelectorAll(".g-opt").forEach((el, i) => el.classList.toggle("hl", i === G.list.i));
  const el = list.querySelector(`.g-opt[data-i="${G.list.i}"]`);
  if (el) el.scrollIntoView({ block: "nearest" });
}
function gridCloseList() {
  const list = document.getElementById("g-list");
  if (list) list.classList.add("hidden");
  if (G) G.list = null;
}
function gridPickList(i) {
  const L = G.list;
  if (!L) return;
  const o = L.opts[i];
  gridCloseList();
  if (!o) return;
  // Over several rows (a whole column picked by its header) the empty rows
  // below the devices stay empty: a value there would make each an error row.
  const g = gridRange(), cells = [], many = g.r1 > g.r0;
  for (let r = g.r0; r <= g.r1; r++) {
    if (many && gridIsBlank(gridRowAt(r))) continue;
    for (let c = g.c0; c <= g.c1; c++) if (G.vc[c] && G.vc[c].kind === L.kind) cells.push([r, c, o.v]);
  }
  gridSetCells(cells);
  gridPaintSel();
  G.wrap.focus({ preventScroll: true });
}
function gridListKey(e) {
  const L = G && G.list;
  if (!L) return;
  e.stopPropagation();
  const n = L.opts.length;
  const go = i => { e.preventDefault(); L.i = Math.max(0, Math.min(n - 1, i)); gridListHL(); };
  if (e.key === "ArrowDown") return go(L.i + 1);
  if (e.key === "ArrowUp") return go(L.i - 1);
  if (e.key === "PageDown") return go(L.i + 10);
  if (e.key === "PageUp") return go(L.i - 10);
  if (e.key === "Home") return go(0);
  if (e.key === "End") return go(n - 1);
  if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); gridPickList(L.i); return; }
  if (e.key === "Escape") { e.preventDefault(); gridCloseList(); G.wrap.focus({ preventScroll: true }); return; }
  // A letter jumps to the next choice that starts with it.
  if (e.key.length === 1 && !e.ctrlKey && !e.altKey) {
    const ch = e.key.toLowerCase();
    for (let k = 1; k <= n; k++) {
      const j = (L.i + k) % n;
      if (L.opts[j].label.toLowerCase().startsWith(ch)) return go(j);
    }
  }
}
// gridShowSel scrolls the selection's moving end into view, except along a
// whole row or column: as in Excel, picking a row by its number (or Shift+
// Space) must not slide the table to its last column, nor a column header
// to the last row.
function gridShowSel() {
  const g = gridRange(), R = G.view.length - 1, C = G.vc.length - 1;
  gridEnsureVisible(G.sel.fr, G.sel.fc, C > 0 && g.c0 === 0 && g.c1 === C, R > 0 && g.r0 === 0 && g.r1 === R);
}
function gridEnsureVisible(r, c, keepX, keepY) {
  const td = G.tds[r] && G.tds[r][c];
  if (!td) return;
  // In the table's own pixels (gridBox): the scroll offsets are in them.
  const w = G.wrap, tb = gridBox(td), z = uiZoom();
  const top = tb.top - w.scrollTop, bottom = tb.bottom - w.scrollTop, x0 = tb.left - w.scrollLeft, x1 = tb.right - w.scrollLeft;
  const head = document.querySelector("#g-table thead").getBoundingClientRect().height / z;
  let left = 46;
  const stick = document.querySelector("#g-table thead th.g-stick");
  if (stick && c > 0) left += stick.getBoundingClientRect().width / z;
  if (keepY) { /* whole column: stay */ }
  else if (top < head) w.scrollTop -= head - top;
  else if (bottom > w.clientHeight - 14) w.scrollTop += bottom - w.clientHeight + 14;
  if (keepX) { /* whole row: stay */ }
  else if (x0 < left) w.scrollLeft -= left - x0;
  else if (x1 > w.clientWidth - 14) w.scrollLeft += x1 - w.clientWidth + 14;
}
function gridSelect(ar, ac, fr, fc) {
  G.sel = { ar, ac, fr: fr ?? ar, fc: fc ?? ac };
  // Any move but Tab ends a run of Tabs (see gridTab / gridEnterDown).
  G.tabC = null;
  gridClampSel();
  gridPaintSel();
  gridShowSel();
}
// Tab … Tab, then Enter: as in Excel, Enter goes down and back to the
// column the Tabs started from. gridTab moves and remembers that column;
// gridEnterDown uses it once.
function gridTab(back) {
  const c = G.tabC ?? G.sel.fc;
  gridMove(0, back ? -1 : 1);
  G.tabC = c;
}
function gridEnterDown(up) {
  const c = G.tabC;
  if (c != null && !up) gridSelect(G.sel.fr + 1, c);
  else gridMove(up ? -1 : 1, 0);
}
function gridMove(dr, dc, extend) {
  const s = G.sel;
  const fr = s.fr + dr, fc = s.fc + dc;
  if (extend) { s.fr = fr; s.fc = fc; gridClampSel(); gridPaintSel(); gridEnsureVisible(s.fr, s.fc); }
  else gridSelect(fr, fc);
}

// ---- edits (every change goes through gridMutate: undo, redraw, autosave) ----
function gridSnap() { return JSON.stringify({ rows: G.rows, deleted: G.deleted }); }
function gridMutate(fn) {
  if (G.busy && !G.allowBusy) { toast(t("保存中です。終わるまでお待ちください"), "err"); return false; }
  const before = gridSnap();
  fn();
  gridApplyDefaults();
  if (G.clip && G.clip.cut && !G.pasting) G.clip = null;
  if (gridSnap() === before) return false;
  G.undo.push(before);
  // Each step keeps the whole table: a big table keeps fewer steps (about
  // 40 MB of text in all, never fewer than 10).
  const max = Math.max(10, Math.min(GRID_UNDO_MAX, Math.floor(20e6 / Math.max(before.length, 1))));
  while (G.undo.length > max) G.undo.shift();
  G.redo = [];
  gridAfterChange();
  return true;
}
function gridAfterChange() {
  gridPad();
  gridView();
  gridRenderBody();
  gridScheduleSave();
}
function gridUndo(redo) {
  if (G.busy) { toast(t("保存中です。終わるまでお待ちください"), "err"); return; }
  const from = redo ? G.redo : G.undo, to = redo ? G.undo : G.redo;
  if (!from.length) return;
  // As in Excel, undo cancels a pending cut or copy (its cells may change).
  G.clip = null;
  to.push(gridSnap());
  const o = JSON.parse(from.pop());
  G.rows = o.rows; G.deleted = o.deleted;
  gridAfterChange();
}
function gridRowAt(r) { return G.rows[G.view[r]]; }
// gridSetCells sets [viewRow, viewCol, text] cells, each normalised for its
// column (a pasted 「はい」 lands as true); [r, c, value, true] stores the
// value as it is.
function gridSetCells(list) {
  return gridMutate(() => list.forEach(([r, c, text, raw]) => {
    const row = gridRowAt(r), col = G.vc[c];
    if (row && col) row.cells[col.key] = raw ? text : gridNorm(col, text);
  }));
}
// gridEditValue is what the editor's text sets a cell to: the text, or the
// cell's own value when the text is still its label — two OS profiles may
// share a display name, and F2 then Enter must not move the cell to the
// other one.
function gridEditValue(row, col, text) {
  const v = row.cells[col.key] || "";
  if (v && !GRID_FREE[col.kind] && col.kind !== "secret" && text === gridLabel(col, v)) return [v, true];
  return [text, false];
}

// ---- cell editor ----
function gridBeginEdit(initial) {
  if (G.edit || !G.view.length || G.busy) return;
  const r = G.sel.fr, c = G.sel.fc;
  const col = G.vc[c], row = gridRowAt(r), td = G.tds[r] && G.tds[r][c];
  if (!col || !row || !td) return;
  gridEnsureVisible(r, c);
  const inp = document.createElement("input");
  inp.className = "g-editor";
  inp.type = col.kind === "secret" && !G.showPw ? "password" : "text";
  inp.spellcheck = false;
  const v = row.cells[col.key] || "";
  inp.value = initial != null ? initial : (col.kind === "secret" ? v : gridLabel(col, v));
  // Suggestions: the column's choices, or (as Excel's AutoComplete) the
  // values already in the column. Never for passwords.
  const opts = gridOptions(col.kind);
  const dl = document.getElementById("g-dl");
  let labels = opts ? opts.map(o => o.label) : [];
  if (col.kind !== "secret" && (!opts || col.kind === "group")) {
    const seen = new Set(labels);
    for (const r of G.rows) { const x = r.cells[col.key]; if (x && !seen.has(x) && seen.size < 300) { seen.add(x); labels.push(x); } }
  }
  if (dl && labels.length && col.kind !== "secret") {
    dl.innerHTML = labels.map(l => `<option value="${esc(l)}"></option>`).join("");
    inp.setAttribute("list", "g-dl");
  }
  const cb = gridBox(td);
  inp.style.left = cb.left + "px";
  inp.style.top = cb.top + "px";
  inp.style.minWidth = Math.max(cb.width, 140) + "px";
  inp.style.height = cb.height + "px";
  G.wrap.appendChild(inp);
  G.edit = { r, c, inp, uid: row.uid, key: col.key, mode: initial != null ? "enter" : "edit" };
  document.getElementById("g-fill").classList.add("hidden");
  inp.focus();
  if (initial == null) inp.setSelectionRange(inp.value.length, inp.value.length);
  inp.addEventListener("keydown", gridEditKey);
  // Focus leaving the editor commits it — a click on a cell, on a toolbar
  // button (パスワードを表示), outside the table — as in Excel. Where the
  // focus is going (a text box, say 絞り込み) is passed on, so the commit
  // does not pull it back to the table. The window losing the focus (Alt+Tab,
  // a click on another window) is not that: nothing in the page took it, and
  // the half-typed value would be committed as it is; the editor stays, and
  // typing goes on when the window is back.
  inp.addEventListener("blur", ev => {
    if (!(G && G.edit && G.edit.inp === inp)) return;
    if (!ev.relatedTarget && !document.hasFocus()) return;
    gridCommitEdit(null, false, ev.relatedTarget);
  });
}
// focusTo: the element taking the focus as the editor closes (a blur), or
// null. Keys go back to the table unless that is a box to type in.
function gridCommitEdit(move, all, focusTo) {
  const e = G.edit;
  if (!e) return;
  G.edit = null;
  const text = e.inp.value;
  e.inp.remove();
  if (all) {
    // Ctrl+Enter over several rows: the empty rows under the devices stay
    // empty (as a paste leaves them); the row being typed in always takes
    // the value.
    const g = gridRange(), list = [], many = g.r1 > g.r0;
    for (let r = g.r0; r <= g.r1; r++) {
      const row = gridRowAt(r);
      if (!row || (many && row.uid !== e.uid && gridIsBlank(row))) continue;
      for (let c = g.c0; c <= g.c1; c++) if (G.vc[c]) list.push([r, c, ...gridEditValue(row, G.vc[c], text)]);
    }
    gridSetCells(list);
  } else {
    // The row may have moved (sorted) while typing: find it by its UID.
    const r = G.view.findIndex(i => G.rows[i].uid === e.uid);
    const c = G.vc.findIndex(x => x.key === e.key);
    if (r >= 0 && c >= 0) gridSetCells([[r, c, ...gridEditValue(G.rows[G.view[r]], G.vc[c], text)]]);
  }
  if (move) gridMove(move[0], move[1]);
  else gridPaintSel();
  const typing = focusTo && /^(INPUT|TEXTAREA|SELECT)$/.test(focusTo.tagName || "");
  if (!typing) G.wrap.focus({ preventScroll: true });
}
function gridCancelEdit() {
  const e = G.edit;
  if (!e) return;
  G.edit = null;
  e.inp.remove();
  gridPaintSel();
  G.wrap.focus({ preventScroll: true });
}
const GRID_ARROWS = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] };
function gridEditKey(ev) {
  ev.stopPropagation();
  // Keys while the IME is converting (Enter to confirm, arrows to pick a
  // candidate) are the IME's, not the table's.
  if (ev.isComposing || ev.keyCode === 229) return;
  // As in Excel: started by typing, an arrow key enters the value and moves
  // (F2 switches to moving within the text, and back).
  if (ev.key === "F2") { ev.preventDefault(); G.edit.mode = G.edit.mode === "enter" ? "edit" : "enter"; return; }
  if (G.edit.mode === "enter" && GRID_ARROWS[ev.key] && !ev.shiftKey && !ev.ctrlKey && !ev.altKey) {
    ev.preventDefault(); gridCommitEdit(GRID_ARROWS[ev.key]); return;
  }
  if (ev.key === "Enter" && (ev.ctrlKey || ev.metaKey)) { ev.preventDefault(); gridCommitEdit(null, true); return; }
  if (ev.key === "Enter") { ev.preventDefault(); gridCommitEdit(null); gridEnterDown(ev.shiftKey); return; }
  if (ev.key === "Tab") { ev.preventDefault(); const c = G.tabC ?? G.sel.fc; gridCommitEdit(ev.shiftKey ? [0, -1] : [0, 1]); G.tabC = c; return; }
  if (ev.key === "Escape") { ev.preventDefault(); gridCancelEdit(); return; }
  // Ctrl+R / Ctrl+D would reload / bookmark the page from inside the editor.
  if ((ev.ctrlKey || ev.metaKey) && ["r", "d", "s"].includes(ev.key.toLowerCase())) ev.preventDefault();
}

// ---- clipboard (tab-separated, as Excel copies and pastes) ----
// A value starting like a formula (= + - @, a tab or CR) would run as one when
// pasted into Excel (checked against Excel 16: "=1+1" pastes as a formula), so
// it goes out with a leading apostrophe, as the CSV export writes it; one that
// starts with an apostrophe gets one too, and pasting back strips exactly one
// — every value comes back as it was.
function gridCellOut(v) { return v && "=+-@\t\r'".includes(v[0]) ? "'" + v : v; }
function gridCellIn(v) { return v && v.length > 1 && v[0] === "'" && "=+-@\t\r'".includes(v[1]) ? v.slice(1) : v; }
function gridTSV(g) {
  const lines = [];
  for (let r = g.r0; r <= g.r1; r++) {
    const row = gridRowAt(r);
    const vals = [];
    for (let c = g.c0; c <= g.c1; c++) {
      const col = G.vc[c];
      const v = gridCellOut(gridCopyText(col, row.cells[col.key]));
      vals.push(/[\t\r\n"]/.test(v) ? '"' + v.replace(/"/g, '""') + '"' : v);
    }
    lines.push(vals.join("\t"));
  }
  return lines.join("\r\n");
}
// gridQuoteEnd: the index of the quote closing a cell that starts at i, or
// -1 when it is not a quoted cell — the quote never closes (a value that
// just starts with "), or what follows the closing quote is not a tab, a
// line end or the end: a cell read as quoted then swallowed every cell
// after it.
function gridQuoteEnd(text, i) {
  for (let j = i + 1; j < text.length; j++) {
    if (text[j] !== '"') continue;
    if (text[j + 1] === '"') { j++; continue; }
    return j + 1 >= text.length || "\t\r\n".includes(text[j + 1]) ? j : -1;
  }
  return -1;
}
function gridParseTSV(text) {
  const rows = [];
  let row = [], cur = "", q = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (q) {
      if (ch === '"') { if (text[i + 1] === '"') { cur += '"'; i++; } else q = false; }
      else cur += ch;
      continue;
    }
    if (ch === '"' && cur === "" && gridQuoteEnd(text, i) >= 0) { q = true; continue; }
    if (ch === "\t") { row.push(cur); cur = ""; continue; }
    if (ch === "\r" || ch === "\n") {
      if (ch === "\r" && text[i + 1] === "\n") i++;
      row.push(cur); rows.push(row); row = []; cur = "";
      continue;
    }
    cur += ch;
  }
  if (cur !== "" || row.length) { row.push(cur); rows.push(row); }
  return rows;
}
// Copy and cut leave a dashed frame round the source, as in Excel. A cut
// empties its cells only when it is pasted (Esc forgets it). Whole rows
// copied here also remember every cell (hidden columns too), for 「コピーし
// た行を挿入」.
async function gridCopy(cut) {
  if (!G.view.length) return;
  const g = gridRange();
  const text = gridTSV(g);
  try { await rt().ClipboardSetText(text); }
  catch (e) { toast(t("コピーできませんでした") + ": " + terr(e), "err"); return; }
  const uids = [], keys = [];
  for (let r = g.r0; r <= g.r1; r++) uids.push(gridRowAt(r).uid);
  for (let c = g.c0; c <= g.c1; c++) keys.push(G.vc[c].key);
  const whole = g.c0 === 0 && g.c1 === G.vc.length - 1;
  // raw: the cells as stored (passwords included, whatever is shown), so a
  // paste of this table's own copy writes the real values.
  const raw = uids.map(u => { const c = G.rows.find(x => x.uid === u).cells; return keys.map(k => c[k] || ""); });
  G.clip = { text, cut, uids, keys, raw, rows: whole ? uids.map(u => ({ ...G.rows.find(x => x.uid === u).cells })) : null };
  gridPaintClip();
  const n = (g.r1 - g.r0 + 1) * (g.c1 - g.c0 + 1);
  if (cut) {
    toast(t("{n} セルを切り取りました（貼り付け先を選んで Ctrl+V。Esc で取り消し）", { n }), "ok");
  } else {
    const pw = !G.showPw && G.vc.slice(g.c0, g.c1 + 1).some(c => c.kind === "secret");
    toast(pw ? t("{n} セルをコピーしました（パスワードは表示中だけコピーされます）", { n }) : t("{n} セルをコピーしました", { n }), "ok");
  }
}
async function gridPaste() {
  let text = "";
  try { text = await rt().ClipboardGetText(); } catch (e) { }
  // A copy of hidden password cells is empty text, yet still this table's
  // own copy (pasted from its stored values).
  const own = G.clip && gridClipText(G.clip.text) === gridClipText(text || "");
  if (!text && !own) { toast(t("クリップボードが空です"), "err"); return; }
  gridPasteText(text || "");
}
function gridClipText(text) {
  if (text.endsWith("\r\n")) return text.slice(0, -2);
  if (text.endsWith("\n")) return text.slice(0, -1);
  return text;
}
function gridPaintClip() {
  const el = document.getElementById("g-clip");
  if (!el) return;
  const c = G.clip;
  const r0 = c ? G.view.findIndex(i => G.rows[i].uid === c.uids[0]) : -1;
  const r1 = c ? G.view.findIndex(i => G.rows[i].uid === c.uids[c.uids.length - 1]) : -1;
  const c0 = c ? G.vc.findIndex(x => x.key === c.keys[0]) : -1;
  const c1 = c ? G.vc.findIndex(x => x.key === c.keys[c.keys.length - 1]) : -1;
  const a = r0 >= 0 && c0 >= 0 && G.tds[r0] && G.tds[r0][c0], b = r1 >= 0 && c1 >= 0 && G.tds[r1] && G.tds[r1][c1];
  if (!a || !b) { el.classList.add("hidden"); return; }
  const ab = gridBox(a), bb = gridBox(b);
  el.style.left = ab.left + "px";
  el.style.top = ab.top + "px";
  el.style.width = (bb.right - ab.left) + "px";
  el.style.height = (bb.bottom - ab.top) + "px";
  el.classList.toggle("cut", !!c.cut);
  el.classList.remove("hidden");
}
function gridPasteText(text) {
  text = gridClipText(text);
  // Pasting what this table cut moves it: the cut cells empty, except
  // those the paste itself writes.
  const own = G.clip && gridClipText(G.clip.text) === text ? G.clip : null;
  const cutSrc = own && own.cut ? own : null;
  const data = own ? own.raw : gridParseTSV(text).map(r => r.map(gridCellIn));
  // One empty cell copied in Excel is a line end alone: pasted, it empties
  // the selection, as it does there.
  if (!data.length) { if (!own && text.trim() === "") gridClear(); return; }
  const h = data.length, w = Math.max(...data.map(r => r.length));
  const g = G.view.length ? gridRange() : { r0: 0, r1: 0, c0: 0, c1: 0 };
  // Columns past the table's right edge are not pasted: said, with the
  // hidden columns named when there are any (a paste never lands in them).
  const over = g.c0 + w - G.vc.length;
  const hiddenCols = G.cols.length > G.vc.length;
  if (over > 0) toast(t("{n} 列は右端を超えるため貼り付けませんでした", { n: over }) + (hiddenCols ? t("（隠している列には入りません。「列の表示…」で表示してから貼り付けてください）") : ""), "warn", { ms: 6000 });
  const sr = g.r1 - g.r0 + 1, sc = g.c1 - g.c0 + 1;
  const list = [];
  let endR = g.r0 + h - 1, endC = Math.min(g.c0 + w - 1, G.vc.length - 1);
  G.pasting = true;
  let pwKept = 0;
  gridMutate(() => {
    // Over several rows (a column picked by its header), the empty rows
    // under the devices stay empty, as gridPickList leaves them: a value
    // there would make each of the 20 padding rows a device with no name.
    const many = sr > 1;
    const skip = r => many && gridIsBlank(gridRowAt(r));
    if (h === 1 && w === 1 && (sr > 1 || sc > 1)) {
      // One value into a selection: every selected cell gets it.
      for (let r = g.r0; r <= g.r1; r++) { if (skip(r)) continue; for (let c = g.c0; c <= g.c1; c++) list.push([r, c, data[0][0]]); }
      endR = g.r1; endC = g.c1;
    } else if ((sr > h || sc > w) && sr % h === 0 && sc % w === 0) {
      // A block into a selection it fits a whole number of times: tiled.
      for (let r = 0; r < sr; r++) { if (skip(g.r0 + r)) continue; for (let c = 0; c < sc; c++) list.push([g.r0 + r, g.c0 + c, (data[r % h][c % w] ?? "")]); }
      endR = g.r1; endC = g.c1;
    } else {
      // Rows past the end become new rows, as in Excel.
      for (let i = 0; i < h; i++) {
        const r = g.r0 + i;
        if (r >= G.view.length) {
          G.rows.push(gridNewRow());
          G.view.push(G.rows.length - 1);
        }
        for (let j = 0; j < w; j++) if (g.c0 + j < G.vc.length) list.push([r, g.c0 + j, data[i][j] ?? ""]);
      }
    }
    const wrote = new Set();
    const keyCol = k => G.cols.find(x => x.key === k);
    list.forEach(([r, c, v]) => {
      const row = gridRowAt(r), col = G.vc[c];
      if (!row || !col) return;
      if (own) v = gridXfer(keyCol(own.keys[(c - g.c0) % own.keys.length]), col, v);
      // A password column reads empty while passwords are hidden (a copy
      // made then has them blank): an empty value pasted over a password
      // leaves it. Delete or the shown passwords clear it on purpose.
      if (col.kind === "secret" && !G.showPw && !own && v === "" && row.cells[col.key]) { pwKept++; return; }
      row.cells[col.key] = gridNorm(col, v);
      wrote.add(row.uid + "\x00" + col.key);
    });
    if (cutSrc) {
      cutSrc.uids.forEach(u => { const row = G.rows.find(x => x.uid === u); if (row) cutSrc.keys.forEach(k => { if (!wrote.has(u + "\x00" + k)) row.cells[k] = ""; }); });
      G.clip = null;
    }
  });
  G.pasting = false;
  // The rule above is silent otherwise: a column pasted from Excel to clear
  // passwords would look as if it had worked.
  if (pwKept) toast(t("パスワード {n} 件は隠れているため残しました（消すには Delete か「パスワードを表示」）", { n: pwKept }), "warn", { ms: 6000 });
  G.sel = { ar: g.r0, ac: g.c0, fr: Math.min(endR, G.view.length - 1), fc: endC };
  gridPaintSel();
  gridShowSel();
}
function gridClear() {
  if (!G.view.length) return;
  const g = gridRange(), list = [];
  for (let r = g.r0; r <= g.r1; r++) for (let c = g.c0; c <= g.c1; c++) list.push([r, c, ""]);
  gridSetCells(list);
}
// Ctrl+D / Ctrl+R: the top row (left column) of the selection copied over
// the rest of it; with one row (column) selected, the one above (left).
function gridFillDown(right) {
  if (!G.view.length) return;
  const g = gridRange(), list = [];
  // Over several rows the empty rows under the devices stay empty (see
  // gridPasteText): Ctrl+D on a column picked by its header fills the
  // devices, not the 20 padding rows.
  const many = g.r1 > g.r0;
  const skip = r => many && gridIsBlank(gridRowAt(r));
  if (!right) {
    const src = g.r0 === g.r1 ? g.r0 - 1 : g.r0;
    if (src < 0) return;
    for (let r = (g.r0 === g.r1 ? g.r0 : g.r0 + 1); r <= g.r1; r++) {
      if (skip(r)) continue;
      for (let c = g.c0; c <= g.c1; c++) list.push([r, c, gridLabelRaw(src, c)]);
    }
  } else {
    const src = g.c0 === g.c1 ? g.c0 - 1 : g.c0;
    if (src < 0) return;
    for (let c = (g.c0 === g.c1 ? g.c0 : g.c0 + 1); c <= g.c1; c++)
      for (let r = g.r0; r <= g.r1; r++) { if (skip(r)) continue; list.push([r, c, gridXfer(G.vc[src], G.vc[c], gridLabelRaw(r, src))]); }
  }
  gridSetCells(list);
}
// The value of a cell in a form that reads back in another column too.
function gridLabelRaw(r, c) {
  return gridRowAt(r).cells[G.vc[c].key] || "";
}
// gridXfer is a value copied from column src into column dst: a password
// (or passphrase) is never written into a column that shows it in clear.
function gridXfer(src, dst, v) {
  return src && src.kind === "secret" && dst && dst.kind !== "secret" ? "" : v;
}

// ---- fill handle: series (core-sw1 → core-sw2, 192.0.2.10 → .11) or copy ----
function gridSeries(vals, n, kind, ctrl) {
  const copy = () => Array.from({ length: n }, (_, i) => vals[i % vals.length]);
  if (!GRID_FREE[kind] || kind === "secret" || kind === "group") return copy();
  const re = /^(.*?)(\d+)$/;
  const ms = vals.map(v => re.exec(v || ""));
  if (ms.some(m => !m) || ms.some(m => m[1] !== ms[0][1])) return copy();
  const nums = ms.map(m => parseInt(m[2], 10));
  let step = 1;
  if (vals.length === 1) {
    // A plain number is copied, text ending in a number counts on (Excel);
    // Ctrl swaps the two.
    const pure = ms[0][1] === "";
    if (pure !== !!ctrl) return copy();
  } else {
    step = nums[1] - nums[0];
    if (nums.some((x, i) => i && x - nums[i - 1] !== step) || ctrl) return copy();
  }
  const width = ms[0][2].startsWith("0") ? ms[0][2].length : 0;
  const out = [];
  for (let i = 1; i <= n; i++) {
    const x = nums[nums.length - 1] + step * i;
    if (x < 0) return copy();
    out.push(ms[0][1] + String(x).padStart(width, "0"));
  }
  return out;
}
function gridFillTarget(g, r, c) {
  if (r > g.r1) return { dir: "down", t: { r0: g.r1 + 1, r1: r, c0: g.c0, c1: g.c1 } };
  if (r < g.r0) return { dir: "up", t: { r0: r, r1: g.r0 - 1, c0: g.c0, c1: g.c1 } };
  if (c > g.c1) return { dir: "right", t: { r0: g.r0, r1: g.r1, c0: g.c1 + 1, c1: c } };
  if (c < g.c0) return { dir: "left", t: { r0: g.r0, r1: g.r1, c0: c, c1: g.c0 - 1 } };
  return null;
}
function gridFillHint(text) {
  const el = document.getElementById("g-status");
  if (!el) return;
  if (text) { el.dataset.keep = el.innerHTML; el.innerHTML = `<b style="color:var(--accent)">${esc(text)}</b>`; }
  else if (el.dataset.keep != null) { el.innerHTML = el.dataset.keep; delete el.dataset.keep; }
}
function gridFill(g, ft, ctrl) {
  const more = ft.t.r1 - (G.view.length - 1);
  const list = [];
  const vert = ft.dir === "down" || ft.dir === "up";
  if (vert) {
    const n = ft.t.r1 - ft.t.r0 + 1;
    for (let c = g.c0; c <= g.c1; c++) {
      const col = G.vc[c];
      let src = [];
      for (let r = g.r0; r <= g.r1; r++) src.push(gridLabelRaw(r, c));
      if (ft.dir === "up") src.reverse();
      const vals = gridSeries(src, n, col.kind, ctrl);
      vals.forEach((v, i) => list.push([ft.dir === "down" ? ft.t.r0 + i : ft.t.r1 - i, c, v]));
    }
  } else {
    const n = ft.t.c1 - ft.t.c0 + 1;
    for (let r = g.r0; r <= g.r1; r++) {
      const src = [];
      for (let c = g.c0; c <= g.c1; c++) src.push([G.vc[c], gridLabelRaw(r, c)]);
      if (ft.dir === "left") src.reverse();
      // Across columns each value reads into a column of its own kind:
      // counting on only makes sense within one, so it is a copy.
      for (let i = 0; i < n; i++) {
        const c = ft.dir === "right" ? ft.t.c0 + i : ft.t.c1 - i;
        const [sc, v] = src[i % src.length];
        list.push([r, c, gridXfer(sc, G.vc[c], v)]);
      }
    }
  }
  // One step to undo, the rows a fill past the end added included.
  gridMutate(() => {
    for (let i = 0; i < more; i++) { G.rows.push(gridNewRow()); G.view.push(G.rows.length - 1); }
    list.forEach(([r, c, text]) => { const row = gridRowAt(r), col = G.vc[c]; if (row && col) row.cells[col.key] = gridNorm(col, text); });
  });
  G.sel = { ar: Math.min(g.r0, ft.t.r0), ac: Math.min(g.c0, ft.t.c0), fr: Math.max(g.r1, ft.t.r1), fc: Math.max(g.c1, ft.t.c1) };
  gridPaintSel();
}

// ---- rows ----
function gridSelRows() {
  const g = gridRange();
  const out = [];
  for (let r = g.r0; r <= g.r1; r++) out.push(gridRowAt(r));
  return out.filter(Boolean);
}
// gridNotSorted refuses an insert in the middle of a sorted view: the new row
// would not show where it was asked for. Moving rows is refused the same way.
function gridNotSorted() {
  if (!G.sort.key) return true;
  toast(t("並べ替え中は行の挿入・複製・移動はできません（「この並び順で確定」か「解除」をしてから）"), "err");
  return false;
}
// gridInsertAt inserts rows above (or below) the selected rows: as many
// empty rows as are selected, or one per entry of cellsList.
function gridInsertAt(below, cellsList) {
  if (G.busy || !gridNotSorted()) return;
  const g = G.view.length ? gridRange() : null;
  const n = cellsList ? cellsList.length : (g ? g.r1 - g.r0 + 1 : 1);
  if (!n) return;
  const at = !g ? G.rows.length : below ? G.rows.indexOf(gridRowAt(g.r1)) + 1 : G.rows.indexOf(gridRowAt(g.r0));
  const fresh = Array.from({ length: n }, (_, i) => cellsList ? gridNewRow(cellsList[i]) : gridNewRow());
  gridMutate(() => G.rows.splice(at, 0, ...fresh));
  gridSelectRows(fresh, g ? g.c0 : 0, g ? g.c1 : G.vc.length - 1, !cellsList);
}
function gridInsertRows() { gridInsertAt(false); }
// gridSelectRows selects the given rows (whole width when wide).
function gridSelectRows(rows, c0, c1, wide) {
  const idx = rows.map(r => G.view.findIndex(i => G.rows[i] === r)).filter(i => i >= 0);
  if (!idx.length) return;
  gridSelect(Math.min(...idx), wide ? 0 : c0, Math.max(...idx), wide ? G.vc.length - 1 : c1);
}
// The row header's ＋: one empty row right under that row.
function gridInsertBelowRow(r) {
  if (G.busy || !gridNotSorted()) return;
  gridSelect(r, 0, r, G.vc.length - 1);
  gridInsertAt(true);
  gridSelect(r + 1, 0);
}
// 「＋ 末尾に行を追加」: the first empty row under the table's last device.
function gridAddRow() {
  let i = G.rows.length;
  while (i > 0 && gridIsBlank(G.rows[i - 1])) i--;
  if (i >= G.rows.length) { gridMutate(() => G.rows.push(gridNewRow())); }
  if (G.sort.key) {
    // Sorted, a row emptied since stays where it is (gridView): the row to
    // type in is the first of the empty ones at the bottom of what shows.
    let v = G.view.length;
    while (v > 0 && gridIsBlank(G.rows[G.view[v - 1]])) v--;
    if (v < G.view.length) { gridSelect(v, 0); gridBeginEdit(null); return; }
  }
  const row = G.rows[i];
  const r = G.view.findIndex(x => G.rows[x] === row);
  gridSelect(r, 0);
  gridBeginEdit(null);
}
// Rows copied in this table come back whole (hidden columns too); rows
// copied from Excel land in the selected columns, as Excel's 「コピーした
// セルの挿入」 does. Rows cut here move instead (they keep being the same
// devices).
async function gridInsertCopied(below) {
  if (G.busy || !gridNotSorted()) return;
  let text = "";
  try { text = await rt().ClipboardGetText(); } catch (e) { }
  text = gridClipText(text || "");
  if (!text) { toast(t("クリップボードが空です。先に行をコピーしてください"), "err"); return; }
  const g = G.view.length ? gridRange() : { r0: 0, r1: 0, c0: 0, c1: 0 };
  const clip = G.clip && G.clip.rows && gridClipText(G.clip.text) === text ? G.clip : null;
  if (clip && clip.cut) {
    const moving = clip.uids.map(u => G.rows.find(x => x.uid === u)).filter(Boolean);
    const anchor = below ? gridRowAt(g.r1) : gridRowAt(g.r0);
    if (moving.includes(anchor)) { toast(t("切り取った行の中には挿入できません"), "err"); return; }
    gridMutate(() => {
      G.rows = G.rows.filter(r => !moving.includes(r));
      const at = G.rows.indexOf(anchor) + (below ? 1 : 0);
      G.rows.splice(at, 0, ...moving);
      G.clip = null;
    });
    gridSelectRows(moving, 0, G.vc.length - 1, true);
    toast(t("{n} 行を移動しました", { n: moving.length }), "ok");
    return;
  }
  let list;
  if (clip) list = clip.rows.map(c => ({ ...c }));
  else {
    list = gridParseTSV(text).map(row => row.map(gridCellIn)).map(row => {
      const cells = {};
      row.forEach((v, j) => { const col = G.vc[g.c0 + j]; if (col) cells[col.key] = gridNorm(col, v); });
      return cells;
    });
  }
  gridInsertAt(below, list);
  toast(t("{n} 行を挿入しました", { n: list.length }), "ok");
}
async function gridCopyRows() {
  if (!G.view.length) return;
  const g = gridRange();
  gridSelect(g.r0, 0, g.r1, G.vc.length - 1);
  await gridCopy(false);
}
// Alt+↑ / Alt+↓: the selected rows swap places with the row above / below.
function gridMoveRows(dir) {
  if (!G.view.length) return;
  if (G.busy || !gridNotSorted()) return;
  const g = gridRange();
  const sel = [];
  for (let r = g.r0; r <= g.r1; r++) sel.push(gridRowAt(r));
  const nb = dir < 0 ? gridRowAt(g.r0 - 1) : gridRowAt(g.r1 + 1);
  if (!nb) return;
  gridMutate(() => {
    G.rows = G.rows.filter(r => !sel.includes(r));
    G.rows.splice(G.rows.indexOf(nb) + (dir > 0 ? 1 : 0), 0, ...sel);
  });
  const keep = { c0: g.c0, c1: g.c1 };
  const idx = sel.map(r => G.view.findIndex(i => G.rows[i] === r));
  G.sel = { ar: Math.min(...idx), ac: keep.c0, fr: Math.max(...idx), fc: keep.c1 };
  gridPaintSel();
  gridShowSel();
}
// The rows as sorted become the table's order (and so the saved order).
function gridSortFix() {
  if (G.busy) { toast(t("保存中です。終わるまでお待ちください"), "err"); return; }
  gridMutate(() => {
    const slots = [...G.view].sort((a, b) => a - b);
    const ordered = G.view.map(i => G.rows[i]);
    const next = G.rows.slice();
    slots.forEach((sl, k) => { next[sl] = ordered[k]; });
    G.rows = next;
  });
  gridClearSort();
  gridRedrawTable(true);
  toast(t("この並び順にしました（保存すると機器の並び順になります）"), "ok");
}
function gridDeleteRows() {
  if (!G.view.length) return;
  const rows = gridSelRows();
  const g = gridRange();
  const did = gridMutate(() => {
    const gone = new Set(rows.map(r => r.uid));
    // Each remembers the nearest row above it that stays, to go back under
    // it if the deletion is called off in the conflict dialog.
    rows.forEach(r => {
      if (!r.id) return;
      let i = G.rows.indexOf(r) - 1;
      while (i >= 0 && gone.has(G.rows[i].uid)) i--;
      G.deleted.push({ uid: r.uid, id: r.id, base: r.base, cells: r.base, after: i >= 0 ? G.rows[i].uid : "" });
    });
    G.rows = G.rows.filter(r => !gone.has(r.uid));
  });
  if (!did) return; // refused while a save runs (gridMutate said so)
  gridSelect(Math.min(g.r0, G.view.length - 1), g.c0);
  const n = rows.filter(r => r.id).length;
  if (n) toast(t("{n} 行を削除しました（保存するまで機器は消えません。元に戻す: Ctrl+Z）", { n }), "ok");
}
function gridDuplicateRows() {
  if (!G.view.length || G.busy || !gridNotSorted()) return;
  const rows = gridSelRows();
  const g = gridRange();
  const taken = new Set(G.rows.map(r => (r.cells.group || "") + "\x00" + (r.cells.name || "")));
  const copies = rows.map(r => {
    const cells = { ...r.cells };
    if (cells.name) {
      let i = 2, nm;
      do { nm = cells.name + "_" + i++; } while (taken.has((cells.group || "") + "\x00" + nm));
      taken.add((cells.group || "") + "\x00" + nm);
      cells.name = nm;
    }
    return gridNewRow(cells);
  });
  const at = G.rows.indexOf(rows[rows.length - 1]) + 1;
  gridMutate(() => G.rows.splice(at, 0, ...copies));
  const r = G.view.findIndex(i => G.rows[i].uid === copies[0].uid);
  gridSelect(r, g.c0, r + copies.length - 1, g.c1);
}

// ---- draft autosave and live check ----
// The draft goes to the backend right after each change (the backend
// batches the vault writes, and writes the last one on lock and on exit), so
// closing the window straight after an edit loses nothing.
function gridScheduleSave() {
  clearTimeout(G.saveT);
  G.saveT = setTimeout(() => gridSaveDraft().catch(e => gridTrouble("draft", e)), 0);
  gridScheduleCheck(700);
}
// gridTrouble notes a draft save or a check that failed (the vault locked
// meanwhile, a disk full): the status line says so until the next one
// succeeds, and a toast once per failure.
function gridTrouble(what, e) {
  if (!G) return;
  const msg = (what === "draft" ? t("下書きを保存できません") : t("検証できません")) + ": " + terr(e);
  G.trouble = G.trouble || {};
  const first = !G.trouble[what];
  G.trouble[what] = msg;
  gridStatus();
  if (first) toast(msg, "err", { ms: 6000 });
}
function gridFine(what) {
  if (G && G.trouble && G.trouble[what]) { delete G.trouble[what]; gridStatus(); }
}
async function gridSaveDraft() {
  if (!G) return;
  clearTimeout(G.saveT); G.saveT = null;
  await App().SaveGridDraft(G.scope, { rows: gridPayloadRows(), deleted: G.deleted, moved: gridMoved() });
  gridFine("draft");
  G.savedAt = new Date();
  const n = gridChangeCount();
  if (n) GRID_COUNTS[G.scope] = n; else delete GRID_COUNTS[G.scope];
  if (!n && gridMoved()) GRID_MOVED[G.scope] = true; else delete GRID_MOVED[G.scope];
  gridStatus();
}
function gridScheduleCheck(ms) {
  clearTimeout(G.chkT);
  G.chkT = setTimeout(() => gridCheck().catch(e => gridTrouble("check", e)), ms);
}
function gridApplyReport(rep) {
  G.errors = {};
  for (const [uid, list] of Object.entries(rep.errors || {})) {
    const m = {};
    list.forEach(e => { m[e.col] = m[e.col] ? m[e.col] + t(" ／ ") + terr(e.msg) : terr(e.msg); });
    G.errors[uid] = m;
  }
  G.conflicts = {};
  (rep.conflicts || []).forEach(c => { G.conflicts[c.uid] = c; });
}
async function gridCheck() {
  if (!G) return;
  const scope = G.scope;
  const rep = await App().ApplyGrid({ scope, rows: gridPayloadRows(), deleted: G.deleted, mode: "check", overwrite: [] });
  if (!G || G.scope !== scope) return;
  gridFine("check");
  gridApplyReport(rep);
  if (!G.edit) gridRenderBody(); else gridStatus();
}

// ---- save ----
// While a save runs the table takes no edits (they would be overwritten by
// the saved rows) and no second save.
async function gridSave() {
  if (G.busy) return;
  if (G.edit) gridCommitEdit();
  if (!gridUnsaved()) { toast(t("保存する変更はありません"), "ok"); return; }
  G.busy = true;
  gridStatus();
  try { await gridSaveRun(); } finally { if (G) { G.busy = false; gridStatus(); } }
}
async function gridSaveRun() {
  const over = [];
  // Rows moved: the order is saved even when no row changed.
  const moved = gridMoved();
  let rep;
  for (;;) {
    rep = await App().ApplyGrid({ scope: G.scope, rows: gridPayloadRows(), deleted: G.deleted, mode: "check", overwrite: over, moved });
    gridApplyReport(rep);
    gridRenderBody();
    const open = (rep.conflicts || []).filter(c => !over.includes(c.uid));
    if (!open.length) break;
    const picked = await gridResolveConflicts(open);
    if (!picked) return;
    over.push(...picked);
  }
  const errRows = Object.keys(rep.errors || {}).length;
  let mode = "all";
  if (errRows) {
    const colOf = k => G.cols.find(c => c.key === k);
    const sample = Object.entries(G.errors).slice(0, 5).map(([uid, m]) => {
      const row = G.rows.find(r => r.uid === uid);
      const name = (row && row.cells.name) || t("（名前なし）");
      return `<li><b>${esc(name)}</b>: ${esc(Object.entries(m).map(([k, msg]) => (colOf(k) ? gridColTitle(colOf(k)) + ": " : "") + msg).join(t(" ／ ")))}</li>`;
    }).join("");
    // Every error row hidden by the filter: said, or the red cells are
    // nowhere to be seen.
    const hidden = G.hidden && Object.keys(G.errors).every(uid => G.hidden.has(uid));
    const c = await uiChoice({
      title: t("エラーのある行があります"),
      message: esc(t("{n} 行にエラーがあります（赤枠のセル。マウスを当てると理由が出ます）。", { n: errRows })) + (hidden ? ` <span style="color:var(--warn)">${esc(t("エラーの行は絞り込みで隠れています。絞り込みを解除してください"))}</span>` : "") + `<ul style="margin:6px 0 0;padding-left:20px;font-size:13px">${sample}</ul>`,
      buttons: [{ id: "cancel", label: t("キャンセル") }, { id: "back", label: t("すべて保存しない（編集に戻る）") }, { id: "valid", label: t("エラーのない行だけ保存（エラー行は下書きとして保存）"), cls: "primary" }],
    });
    if (c === "back") { gridFocusFirstError(); return; }
    if (c !== "valid") return;
    mode = "valid";
  } else {
    const parts = [];
    if (rep.added) parts.push(t("追加 {n} 台", { n: rep.added }));
    if (rep.changed) parts.push(t("変更 {n} 台", { n: rep.changed }));
    if (rep.deleted) parts.push(t("削除 {n} 台", { n: rep.deleted }));
    if (rep.reordered) parts.push(t("並び順の変更"));
    // Moved, but the devices are stored in this very order already (set
    // elsewhere meanwhile): nothing to write.
    if (moved && !gridChangeCount() && !parts.length) { G.order0 = G.rows.filter(r => r.id).map(r => r.id); gridStatus(); toast(t("保存する変更はありません"), "ok"); return; }
    // Every conflict answered 「他の画面での変更を残す」 leaves nothing to
    // write: said, instead of asking about an empty list.
    if (!parts.length && !gridChangeCount()) { toast(t("保存する変更はありません"), "ok"); return; }
    // Only rows deleted here that are gone elsewhere too (rep.deleted does
    // not count them): the question names them, and the save takes them
    // off the table's list of deletions.
    if (!parts.length && G.deleted.length) parts.push(t("削除 {n} 台", { n: G.deleted.length }));
    if (!(await uiConfirm({ title: t("表の変更を保存"), message: esc(t("{list} を保存しますか？", { list: parts.join(t("・")) })), okLabel: t("保存する"), danger: !!rep.deleted }))) return;
  }
  rep = await App().ApplyGrid({ scope: G.scope, rows: gridPayloadRows(), deleted: G.deleted, mode, overwrite: over, moved });
  await gridAfterSave(rep);
}
async function gridAfterSave(rep) {
  const saved = rep.saved || {};
  G.rows = G.rows.map(r => saved[r.uid] ? { ...saved[r.uid], uid: r.uid } : r);
  const gone = new Set(rep.savedDeletes || []);
  G.deleted = G.deleted.filter(d => !gone.has(d.id));
  const n0 = Object.keys(saved).length + gone.size;
  if (rep.applied || n0) { G.undo = []; G.redo = []; }
  // A save writes the table's row order: it is the stored order from here.
  if (rep.applied) G.order0 = G.rows.filter(r => r.id).map(r => r.id);
  gridPad();
  const left = gridChangeCount();
  if (left || gridMoved()) await gridSaveDraft(); else { await App().DiscardGridDraft(G.scope); delete GRID_COUNTS[G.scope]; delete GRID_MOVED[G.scope]; }
  await refreshInventory();
  await gridCheck();
  gridView(); gridRenderBody();
  // The rows left as a draft are the error rows: the first is brought
  // into view, as 「すべて保存しない」 does.
  if (Object.keys(G.errors).length) gridFocusFirstError();
  const n = Object.keys(saved).length + gone.size;
  if (!rep.applied && !n) { toast(t("保存できる行がありませんでした"), "err"); return; }
  if (!n) { toast(t("並び順を保存しました"), "ok"); return; }
  // The undo steps went with the save (they held the rows as they were
  // before it): said, since the rows left as a draft can no longer be
  // taken back with Ctrl+Z.
  toast(left ? t("{n} 台分を保存しました。保存できなかった {m} 行は下書きに残しています（元に戻す履歴は保存でリセットされました）", { n, m: left }) : t("{n} 台分を保存しました", { n }), "ok", left ? { ms: 6000 } : undefined);
}
function gridFocusFirstError() {
  for (let r = 0; r < G.view.length; r++) {
    const e = G.errors[gridRowAt(r).uid];
    if (!e) continue;
    const c = G.vc.findIndex(col => e[col.key]);
    gridSelect(r, Math.max(0, c));
    if (c < 0) toast(t("エラーの列が表示されていません。「列の表示…」で表示してください"), "err");
    return;
  }
  // None in sight: the error rows are hidden by the filter.
  if (Object.keys(G.errors).length) toast(t("エラーの行は絞り込みで隠れています。絞り込みを解除してください"), "err");
}
// Rows whose device changed or went elsewhere since the table read it: for
// each, keep the table's version or the other one. Resolves to the UIDs to
// save over, or null when cancelled.
function gridResolveConflicts(list) {
  return new Promise(resolve => {
    const colOf = k => G.cols.find(c => c.key === k) || { key: k, ja: k, kind: "text" };
    const item = c => {
      const del = c.uid.startsWith("del:");
      const what = c.gone ? t("他の画面で削除されています") : del ? t("この表で削除しましたが、他の画面で変更されています") : t("他の画面で変更されています");
      const diffs = (c.diffs || []).map(d => { const col = colOf(d.col); return `<tr><td>${esc(gridColTitle(col))}</td><td>${esc(gridLabel(col, d.theirs))}</td><td>${del ? "" : esc(gridLabel(col, d.mine))}</td></tr>`; }).join("");
      const mine = c.gone ? t("この表の内容で作り直す") : del ? t("削除する") : t("この表の内容で上書き");
      const theirs = c.gone ? t("削除を受け入れる（この行を消す）") : del ? t("削除をやめる") : t("他の画面での変更を残す（この行の編集を取り消す）");
      return `<div class="card" style="padding:10px 12px;margin:8px 0">
        <b>${esc(c.name || "")}</b> <span class="muted" style="font-size:12px">${esc(what)}</span>
        ${diffs ? `<table style="font-size:12px;margin:6px 0"><thead><tr><th>${esc(t("列"))}</th><th>${esc(t("他の画面での変更後"))}</th><th>${esc(del ? "" : t("この表の値"))}</th></tr></thead><tbody>${diffs}</tbody></table>` : ""}
        <label style="display:block;font-size:13px"><input type="radio" name="gc-${esc(c.uid)}" value="mine" checked style="width:auto"> ${esc(mine)}</label>
        <label style="display:block;font-size:13px"><input type="radio" name="gc-${esc(c.uid)}" value="theirs" style="width:auto"> ${esc(theirs)}</label>
      </div>`;
    };
    const node = h(`<div>
      <h3>${esc(t("他の画面での変更と重なっています"))}</h3>
      <p class="muted" style="font-size:13px;margin-top:-6px">${esc(t("表を開いてから、次の機器が機器の編集画面などで変更・削除されました。どちらを残すか選んでください。"))}</p>
      <div style="max-height:55vh;overflow:auto">${list.map(item).join("")}</div>
      <div class="modal-actions"><button class="btn" id="gc-cancel">${esc(t("キャンセル"))}</button><button class="btn primary" id="gc-ok">${esc(t("決定"))}</button></div>
    </div>`);
    openModal(node, "mid");
    node.querySelector("#gc-cancel").onclick = () => { closeModal(); resolve(null); };
    node.querySelector("#gc-ok").onclick = () => {
      const over = [];
      // Part of the save in progress: the one edit allowed while it runs.
      G.allowBusy = true;
      gridMutate(() => list.forEach(c => {
        const pick = node.querySelector(`input[name="gc-${CSS.escape(c.uid)}"]:checked`).value;
        if (pick === "mine") { over.push(c.uid); return; }
        if (c.uid.startsWith("del:")) {
          const was = G.deleted.find(d => d.id === c.id);
          G.deleted = G.deleted.filter(d => d.id !== c.id);
          let end = G.rows.length;
          while (end > 0 && gridIsBlank(G.rows[end - 1])) end--;
          const anchor = was && was.after ? G.rows.findIndex(r => r.uid === was.after) : -1;
          const at = was && was.after === "" ? 0 : anchor >= 0 ? anchor + 1 : end;
          G.rows.splice(at, 0, { uid: c.id, id: c.id, base: c.current, cells: { ...c.current } });
        } else if (c.gone) {
          G.rows = G.rows.filter(r => r.uid !== c.uid);
        } else {
          const row = G.rows.find(r => r.uid === c.uid);
          if (row) { row.base = c.current; row.cells = { ...c.current }; }
        }
      }));
      G.allowBusy = false;
      closeModal();
      resolve(over);
    };
  });
}

// ---- find / replace ----
function gridFind(replace) {
  const bar = document.getElementById("g-findbar");
  const g = gridRange();
  const multi = G.view.length && (g.r1 > g.r0 || g.c1 > g.c0);
  G.findRange = null;
  if (multi) {
    const uids = new Set(), keys = new Set();
    for (let r = g.r0; r <= g.r1; r++) uids.add(gridRowAt(r).uid);
    for (let c = g.c0; c <= g.c1; c++) keys.add(G.vc[c].key);
    G.findRange = { uids, keys };
  }
  bar.innerHTML = `
    <input id="gf-q" class="btn" style="width:200px;text-align:left;cursor:text" placeholder="${esc(t("検索する文字"))}" value="${esc(G.findQ || "")}">
    ${replace ? `<input id="gf-r" class="btn" style="width:200px;text-align:left;cursor:text" placeholder="${esc(t("置換後の文字"))}" value="${esc(G.findR || "")}">` : ""}
    ${multi ? `<label style="font-size:13px;display:flex;align-items:center;gap:4px"><input type="checkbox" id="gf-sel" checked style="width:auto">${esc(t("選択範囲のみ"))}</label>` : ""}
    <label style="font-size:13px;display:flex;align-items:center;gap:4px"><input type="checkbox" id="gf-case" ${G.findCase ? "checked" : ""} style="width:auto">${esc(t("大文字と小文字を区別"))}</label>
    <label style="font-size:13px;display:flex;align-items:center;gap:4px"><input type="checkbox" id="gf-whole" ${G.findWhole ? "checked" : ""} style="width:auto">${esc(t("セル全体が一致"))}</label>
    <button class="btn sm" id="gf-prev">${esc(t("前へ"))}</button>
    <button class="btn sm" id="gf-next">${esc(t("次へ"))}</button>
    ${replace ? `<button class="btn sm" id="gf-rep">${esc(t("置換"))}</button><button class="btn sm" id="gf-all">${esc(t("すべて置換"))}</button>` : ""}
    <span class="muted" id="gf-info" style="font-size:12px"></span>
    <button class="btn sm" id="gf-close" data-tip="${esc(t("閉じる（Esc）"))}">×</button>`;
  bar.classList.remove("hidden");
  const q = bar.querySelector("#gf-q");
  q.focus(); q.select();
  const close = () => { bar.classList.add("hidden"); bar.innerHTML = ""; G.wrap.focus({ preventScroll: true }); };
  bar.querySelector("#gf-close").onclick = close;
  bar.querySelector("#gf-next").onclick = () => gridFindStep(1);
  bar.querySelector("#gf-prev").onclick = () => gridFindStep(-1);
  if (replace) {
    bar.querySelector("#gf-rep").onclick = gridReplaceOne;
    bar.querySelector("#gf-all").onclick = gridReplaceAll;
  }
  bar.onkeydown = e => {
    e.stopPropagation();
    // Enter and Esc while the IME is converting are the IME's.
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === "Escape") { e.preventDefault(); close(); }
    else if (e.key === "Enter") { e.preventDefault(); gridFindStep(e.shiftKey ? -1 : 1); }
    else if ((e.ctrlKey || e.metaKey) && ["r", "d", "s"].includes(e.key.toLowerCase())) e.preventDefault();
  };
  bar.oninput = () => { G.findQ = q.value; const r = bar.querySelector("#gf-r"); if (r) G.findR = r.value; };
  bar.onchange = () => { G.findCase = bar.querySelector("#gf-case").checked; G.findWhole = bar.querySelector("#gf-whole").checked; };
}
function gridHit(text) {
  const q = G.findQ || "";
  const a = G.findCase ? text : text.toLowerCase(), b = G.findCase ? q : q.toLowerCase();
  return G.findWhole ? a === b : a.includes(b);
}
function gridMatches() {
  const q = G.findQ || "";
  if (!q) return [];
  const sel = document.getElementById("gf-sel");
  const only = sel && sel.checked && G.findRange ? G.findRange : null;
  const out = [];
  for (let r = 0; r < G.view.length; r++) for (let c = 0; c < G.vc.length; c++) {
    const col = G.vc[c];
    if (only && !(only.uids.has(gridRowAt(r).uid) && only.keys.has(col.key))) continue;
    if (col.kind === "secret" && !G.showPw) continue;
    if (gridHit(gridLabel(col, gridRowAt(r).cells[col.key]))) out.push([r, c]);
  }
  return out;
}
function gridFindStep(dir) {
  const m = gridMatches();
  const info = document.getElementById("gf-info");
  if (!m.length) { if (info) info.textContent = t("見つかりません"); return; }
  const at = G.sel.fr * 10000 + G.sel.fc;
  let i = dir > 0 ? m.findIndex(([r, c]) => r * 10000 + c > at) : m.map(([r, c]) => r * 10000 + c < at).lastIndexOf(true);
  if (i < 0) i = dir > 0 ? 0 : m.length - 1;
  const keep = G.findRange;
  G.sel = { ar: m[i][0], ac: m[i][1], fr: m[i][0], fc: m[i][1] };
  gridPaintSel(); gridEnsureVisible(m[i][0], m[i][1]);
  G.findRange = keep;
  if (info) info.textContent = t("{n} 件中 {i} 件目", { n: m.length, i: i + 1 });
}
// gridReplaced is the cell's value after the replacement, or null when the
// column has fixed choices and the result is none of them ("S" → "T" over
// 「SSH」 would store "TSH"): the cell is left as it is.
function gridReplaced(col, v) {
  const q = G.findQ || "";
  let out;
  if (G.findWhole) out = gridNorm(col, G.findR || "");
  else {
    const re = new RegExp(q.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), G.findCase ? "g" : "gi");
    out = gridNorm(col, gridLabelRawVal(col, v).replace(re, () => G.findR || ""));
  }
  const opts = gridChoices(col);
  if (opts && out !== "" && !opts.some(o => o.v === out)) return null;
  return out;
}
function gridLabelRawVal(col, v) { return col.kind === "secret" || GRID_FREE[col.kind] ? (v || "") : gridLabel(col, v); }
function gridReplaceOne() {
  const m = gridMatches();
  const hit = m.find(([r, c]) => r === G.sel.fr && c === G.sel.fc);
  if (hit) {
    const col = G.vc[hit[1]], row = gridRowAt(hit[0]);
    const nv = gridReplaced(col, row.cells[col.key]);
    if (nv === null) toast(t("置換後の値が選択肢にないため飛ばしました"), "warn");
    else gridMutate(() => { row.cells[col.key] = nv; });
  }
  gridFindStep(1);
}
function gridReplaceAll() {
  const m = gridMatches();
  if (!m.length) { document.getElementById("gf-info").textContent = t("見つかりません"); return; }
  const cells = m.map(([r, c]) => [gridRowAt(r), G.vc[c]]);
  let skipped = 0;
  gridMutate(() => cells.forEach(([row, col]) => {
    const nv = gridReplaced(col, row.cells[col.key]);
    if (nv === null) skipped++; else row.cells[col.key] = nv;
  }));
  if (skipped) toast(t("{n} 件を置換しました（{m} 件は置換後の値が選択肢にないため飛ばしました）", { n: m.length - skipped, m: skipped }), "warn", { ms: 6000 });
  else toast(t("{n} 件を置換しました", { n: m.length }), "ok");
}

// ---- columns ----
function gridColsDialog() {
  const own = G.cols.filter(c => !c.hop);
  const hops = [...new Set(G.cols.filter(c => c.hop).map(c => c.hop))];
  const node = h(`<div>
    <h3>${esc(t("列の表示"))}</h3>
    <p class="muted" style="font-size:13px;margin-top:-6px">${esc(t("表に出す列を選びます（この PC に記憶します）。隠した列の値はそのまま保存されます。"))}</p>
    <div style="display:grid;grid-template-columns:repeat(3,1fr);gap:4px 12px;font-size:13px">
      ${own.map(c => `<label style="display:flex;gap:6px;align-items:center"><input type="checkbox" data-col="${esc(c.key)}" ${G.vis.has(c.key) ? "checked" : ""} ${c.key === "name" ? "disabled" : ""} style="width:auto">${esc(gridColTitle(c))}</label>`).join("")}
    </div>
    <div class="section-label" style="margin-top:12px">${esc(t("踏み台（段ごとにまとめて）"))}</div>
    <div class="row-inline" style="gap:14px;font-size:13px;flex-wrap:wrap">
      ${hops.map(n => `<label style="display:flex;gap:6px;align-items:center"><input type="checkbox" data-hop="${n}" ${G.cols.some(c => c.hop === n && G.vis.has(c.key)) ? "checked" : ""} style="width:auto">${esc(t("踏み台{n}", { n }))}</label>`).join("")}
    </div>
    <div class="row-inline" style="gap:6px;margin-top:12px">
      <button class="btn sm" id="gv-basic" type="button">${esc(t("基本の列だけ"))}</button>
      <button class="btn sm" id="gv-all" type="button">${esc(t("すべて表示"))}</button>
    </div>
    <div class="modal-actions">
      <button class="btn" id="gv-ok" type="button">${esc(t("閉じる"))}</button>
    </div>
  </div>`);
  openModal(node, "mid");
  // "-hopN" (the hop stays hidden when a device gets that hop, gridLoadVis)
  // is set only for a hop that was shown and is unchecked here, or one a
  // device has: marking every unchecked hop stopped the automatic showing
  // of a hop for good before any device had it.
  const wasOn = new Set([...node.querySelectorAll("[data-hop]")].filter(b => b.checked).map(b => +b.dataset.hop));
  const apply = () => {
    const vis = new Set(["name"]);
    const used = new Set(gridHopsUsed());
    node.querySelectorAll("[data-col]").forEach(b => { if (b.checked) vis.add(b.dataset.col); });
    node.querySelectorAll("[data-hop]").forEach(b => {
      const n = +b.dataset.hop;
      if (b.checked) { G.cols.filter(c => c.hop === n).forEach(c => vis.add(c.key)); wasOn.add(n); }
      else if (wasOn.has(n) || used.has(n)) vis.add("-hop" + n);
    });
    G.vis = vis;
    // Hiding the sort column would leave the sort on with no ▲▼ in sight.
    if (G.sort.key && !vis.has(G.sort.key)) gridClearSort();
    gridSaveVis();
    gridRedrawTable(false); // the focus stays in the dialog
  };
  node.querySelectorAll("input").forEach(b => b.onchange = apply);
  node.querySelector("#gv-basic").onclick = () => {
    const basic = ["name", "group", "site", "role", "host", "conn", "port", "osType", "commandSet", "enabled"];
    node.querySelectorAll("[data-col]").forEach(b => { b.checked = basic.includes(b.dataset.col); });
    node.querySelectorAll("[data-hop]").forEach(b => { b.checked = false; });
    apply();
  };
  node.querySelector("#gv-all").onclick = () => { node.querySelectorAll("input").forEach(b => { b.checked = true; }); apply(); };
  node.querySelector("#gv-ok").onclick = closeModal;
}

// ---- column header menu: sort, filter by value, hide (the ▾, or right-click) ----
function gridHeaderMenu(key, anchor) {
  document.querySelectorAll(".g-hpop").forEach(x => x.remove());
  const col = G.cols.find(c => c.key === key);
  if (!col) return;
  const counts = new Map();
  G.rows.forEach(r => { if (gridIsBlank(r)) return; const l = gridLabel(col, r.cells[key]); counts.set(l, (counts.get(l) || 0) + 1); });
  const vals = [...counts.keys()].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  const cur = G.colFilter[key];
  const pop = h(`<div class="g-hpop">
    <button class="g-hi" data-a="asc">${esc(t("昇順で並べ替え"))}</button>
    <button class="g-hi" data-a="desc">${esc(t("降順で並べ替え"))}</button>
    ${G.sort.key ? `<button class="g-hi" data-a="nosort">${esc(t("並べ替えを解除"))}</button>` : ""}
    <div class="g-hsep"></div>
    <div class="g-hlabel">${esc(t("値で絞り込み"))}</div>
    <input class="g-hq" placeholder="${esc(t("値を探す"))}">
    <label class="g-hv"><input type="checkbox" data-all checked style="width:auto"> ${esc(t("（すべて選択）"))}</label>
    <div class="g-hlist">${vals.map(v => `<label class="g-hv"><input type="checkbox" data-v="${esc(v)}" ${!cur || cur.has(v) ? "checked" : ""} style="width:auto"> ${esc(v === "" ? t("（空白）") : v)} <span class="muted">${counts.get(v)}</span></label>`).join("")}</div>
    <div class="row-inline" style="gap:6px;margin-top:6px">
      <button class="btn sm primary" data-a="ok">${esc(t("絞り込む"))}</button>
      <button class="btn sm" data-a="clear">${esc(t("絞り込みを解除"))}</button>
    </div>
    <div class="g-hsep"></div>
    ${key !== "name" ? `<button class="g-hi" data-a="hide">${esc(t("この列を隠す"))}</button>` : ""}
  </div>`);
  document.body.appendChild(pop);
  // Fixed to the window, in page pixels: the rect and the window size are
  // in window pixels (app.js uiZoom).
  const r = anchor.getBoundingClientRect(), z = uiZoom();
  pop.style.left = Math.min(r.left / z, window.innerWidth / z - pop.offsetWidth - 8) + "px";
  pop.style.top = Math.min(r.bottom / z + 2, window.innerHeight / z - pop.offsetHeight - 8) + "px";
  const boxes = () => [...pop.querySelectorAll("[data-v]")];
  const all = pop.querySelector("[data-all]");
  all.checked = boxes().every(b => b.checked);
  all.onchange = () => boxes().forEach(b => { if (b.parentElement.style.display !== "none") b.checked = all.checked; });
  pop.querySelector(".g-hq").oninput = ev => {
    const q = ev.target.value.toLowerCase();
    boxes().forEach(b => { b.parentElement.style.display = b.dataset.v.toLowerCase().includes(q) ? "" : "none"; });
  };
  const close = () => { pop.remove(); document.removeEventListener("mousedown", outside, true); if (G && G.wrap) G.wrap.focus({ preventScroll: true }); };
  const outside = ev => { if (!pop.contains(ev.target)) close(); };
  setTimeout(() => document.addEventListener("mousedown", outside, true), 0);
  pop.onkeydown = ev => { if (ev.isComposing || ev.keyCode === 229) return; if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); close(); } };
  pop.querySelectorAll("[data-a]").forEach(b => b.onclick = () => {
    const a = b.dataset.a;
    if (a === "asc" || a === "desc") { G.sort = { key, dir: a === "asc" ? 1 : -1 }; gridResort(); }
    else if (a === "nosort") gridClearSort();
    else if (a === "ok") {
      const on = boxes().filter(x => x.checked).map(x => x.dataset.v);
      if (on.length === vals.length) delete G.colFilter[key]; else G.colFilter[key] = new Set(on);
    } else if (a === "clear") delete G.colFilter[key];
    else if (a === "hide") {
      // Hiding the sort column would leave the sort on with no ▲▼ in sight.
      if (G.sort.key === key) gridClearSort();
      G.vis.delete(key);
      // The hop's last column hidden: the hop stays hidden (gridLoadVis).
      if (col.hop && !G.cols.some(c => c.hop === col.hop && G.vis.has(c.key))) G.vis.add("-hop" + col.hop);
      gridSaveVis();
    }
    close(); // puts the focus back on the table
    gridRedrawTable(false);
  });
  pop.querySelector(".g-hq").focus();
}
// Double-click on a column's edge: as wide as its widest value.
function gridAutoFit(c) {
  const col = G.vc[c];
  if (!col) return;
  const span = document.createElement("span");
  span.style.cssText = "position:absolute;visibility:hidden;white-space:nowrap;font-size:13px";
  document.body.appendChild(span);
  let w = 0;
  const texts = [gridColTitle(col)].concat(G.view.map(i => gridLabel(col, G.rows[i].cells[col.key])));
  texts.forEach(x => { span.textContent = x; w = Math.max(w, span.offsetWidth); });
  span.remove();
  w = Math.max(50, Math.min(600, w + 34));
  gridSetColW(col.key, w);
  // Only the width changes: the column's <col> takes it (as a drag of the
  // edge does) and the selection is painted where the cells now are.
  const el = document.querySelectorAll("#g-table col")[c + 1];
  if (el) el.style.width = w + "px";
  gridPaintSel();
}
// Double-click on the fill handle: down to the table's last device row.
function gridFillToEnd() {
  const g = gridRange();
  let last = -1;
  G.view.forEach((i, r) => { if (!gridIsBlank(G.rows[i])) last = r; });
  if (last <= g.r1) return;
  gridFill(g, { dir: "down", t: { r0: g.r1 + 1, r1: last, c0: g.c0, c1: g.c1 } }, false);
}

// ---- wiring ----
let gridDrag = null; // {mode: "cell"|"row"|"col"|"fill", ...}
function gridCellAt(x, y) {
  const el = document.elementFromPoint(x, y);
  if (!el) return null;
  const td = el.closest("#g-body td[data-r]");
  if (td) return { r: +td.dataset.r, c: +td.dataset.c };
  const rh = el.closest("#g-body th.g-rh");
  if (rh) return { r: +rh.dataset.r, c: null };
  const ch = el.closest("#g-table thead th[data-c]");
  if (ch) return { r: null, c: +ch.dataset.c };
  return null;
}
function gridWire(root) {
  const $g = id => document.getElementById(id);
  $g("g-close").onclick = () => gridClose().catch(e => toast(terr(e), "err"));
  $g("g-close2").onclick = () => gridClose().catch(e => toast(terr(e), "err"));
  $g("g-ins-above").onclick = () => gridInsertAt(false);
  $g("g-ins-below").onclick = () => gridInsertAt(true);
  $g("g-copyrows").onclick = () => gridCopyRows();
  $g("g-pasterows").onclick = e => gridInsertCopied(e.shiftKey);
  $g("g-duprows").onclick = gridDuplicateRows;
  $g("g-up").onclick = () => gridMoveRows(-1);
  $g("g-down").onclick = () => gridMoveRows(1);
  $g("g-delrows").onclick = gridDeleteRows;
  // Toolbar buttons act on the table's selection: give the focus back.
  root.querySelectorAll(".g-tools button, #g-undo, #g-redo").forEach(b => b.addEventListener("click", () => { if (G && G.wrap) G.wrap.focus({ preventScroll: true }); }));
  $g("g-undo").onclick = () => gridUndo(false);
  $g("g-redo").onclick = () => gridUndo(true);
  $g("g-find").onclick = () => gridFind(true);
  $g("g-cols").onclick = gridColsDialog;
  // パスワードを表示 redraws the rows in place (gridRedrawRows): the scroll
  // offset is never touched, a cursor off screen stays off screen, as in
  // Excel. The filters match what is shown (●●●● while hidden), so they are
  // worked out again.
  $g("g-pw").onclick = () => {
    G.showPw = !G.showPw;
    $g("g-pw").textContent = G.showPw ? t("パスワードを隠す") : t("パスワードを表示");
    gridRedrawRows();
    G.wrap.focus({ preventScroll: true });
  };
  $g("g-save").onclick = () => gridSave().catch(e => toast(t("保存失敗") + ": " + terr(e), "err"));
  $g("g-addrow").onclick = gridAddRow;
  $g("g-discard").onclick = async () => {
    if (G.busy) { toast(t("保存中です。終わるまでお待ちください"), "err"); return; }
    if (!gridUnsaved()) { toast(t("破棄する変更はありません"), "ok"); return; }
    if (!(await uiConfirm({ title: t("下書きを破棄"), message: esc(gridChangeCount() ? t("この表の保存していない変更（{n} 行）をすべて取り消し、保存済みの内容に戻します。", { n: gridChangeCount() }) : t("並び順の変更を取り消し、保存済みの並び順に戻します。")), okLabel: t("破棄する"), danger: true }))) return;
    await App().DiscardGridDraft(G.scope);
    delete GRID_COUNTS[G.scope];
    delete GRID_MOVED[G.scope];
    const scope = G.scope;
    G = null;
    try { await openGrid(scope); }
    catch (e) {
      toast(t("表を開けません") + ": " + terr(e), "err");
      deviceView = { mode: "list", group: scope === GRID_UNGROUPED ? DEV_UNGROUPED : (scope || null) };
      renderDevices();
    }
  };
  const filt = $g("g-filter");
  // The rows follow a pause in the typing, not an IME conversion in
  // progress (wireFilterInput, app.js).
  wireFilterInput(filt, () => { if (!G || !G.mounted) return; G.filter = filt.value; gridRedrawRows(); });
  filt.onkeydown = e => { if (e.isComposing || e.keyCode === 229) return; if (e.key === "Enter" || e.key === "Escape") { e.preventDefault(); G.wrap.focus(); } };
  gridWireHead(root);
  const wrap = G.wrap;
  wrap.addEventListener("scroll", () => { if (!gridDrag) gridPaintSel(); });
  const glist = document.getElementById("g-list");
  glist.addEventListener("keydown", gridListKey);
  glist.addEventListener("blur", () => setTimeout(() => { if (G && G.list && document.activeElement !== glist) gridCloseList(); }, 0));
  wrap.addEventListener("mousedown", e => {
    if (e.target.closest(".g-editor") || e.target.closest(".g-hmenu")) return;
    if (e.button !== 0) return;
    const opt = e.target.closest(".g-opt");
    if (opt) { e.preventDefault(); gridPickList(+opt.dataset.i); return; }
    if (e.target.closest("#g-list")) { e.preventDefault(); return; }
    if (e.target.id === "g-dd") {
      e.preventDefault();
      const open = !!G.list;
      gridCloseList();
      if (!open) gridOpenList(); else G.wrap.focus({ preventScroll: true });
      return;
    }
    if (G.list) gridCloseList();
    if (G.edit) gridCommitEdit();
    const ins = e.target.closest(".g-ins");
    if (ins) { e.preventDefault(); gridInsertBelowRow(+ins.dataset.ins); return; }
    const rz = e.target.closest(".g-rz");
    if (rz) {
      const c = +rz.dataset.rz;
      gridDrag = { mode: "rz", c, x: e.clientX, w: document.querySelectorAll("#g-table col")[c + 1].getBoundingClientRect().width / uiZoom() || gridColW(G.vc[c]) };
      e.preventDefault(); e.stopPropagation();
      return;
    }
    if (e.target.id === "g-fill") {
      gridDrag = { mode: "fill", g: gridRange(), ft: null };
      e.preventDefault();
      return;
    }
    const corner = e.target.closest(".g-corner");
    const at = corner ? null : gridCellAt(e.clientX, e.clientY);
    const R = G.view.length - 1, C = G.vc.length - 1;
    if (corner) { gridSelect(0, 0, R, C); }
    else if (at && at.r != null && at.c != null) {
      if (e.shiftKey) { G.sel.fr = at.r; G.sel.fc = at.c; gridPaintSel(); }
      else gridSelect(at.r, at.c);
      gridDrag = { mode: "cell" };
    } else if (at && at.r != null) {
      if (e.shiftKey) { G.sel.fr = at.r; G.sel.ac = 0; G.sel.fc = C; gridPaintSel(); }
      else gridSelect(at.r, 0, at.r, C);
      gridDrag = { mode: "row" };
    } else if (at && at.c != null) {
      if (e.shiftKey) { G.sel.fc = at.c; G.sel.ar = 0; G.sel.fr = R; gridPaintSel(); }
      else gridSelect(0, at.c, R, at.c);
      gridDrag = { mode: "col" };
    } else return;
    wrap.focus({ preventScroll: true });
    e.preventDefault();
  });
  wrap.addEventListener("dblclick", e => {
    if (e.target.id === "g-fill") { gridFillToEnd(); return; }
    const rz = e.target.closest(".g-rz");
    if (rz) { gridAutoFit(+rz.dataset.rz); return; }
    const at = gridCellAt(e.clientX, e.clientY);
    if (at && at.r != null && at.c != null) {
      gridSelect(at.r, at.c);
      if (gridChoices(G.vc[at.c])) gridOpenList(); else gridBeginEdit(null);
    }
  });
  wrap.addEventListener("contextmenu", e => {
    e.preventDefault(); e.stopPropagation();
    closeCtxMenu();
    if (G.edit) gridCommitEdit();
    const at = gridCellAt(e.clientX, e.clientY);
    if (at && at.r == null && at.c != null) { gridHeaderMenu(G.vc[at.c].key, e.target.closest("th")); return; }
    const g = gridRange();
    if (at && at.r != null && at.c != null && !(at.r >= g.r0 && at.r <= g.r1 && at.c >= g.c0 && at.c <= g.c1)) gridSelect(at.r, at.c);
    else if (at && at.r != null && at.c == null && !(at.r >= g.r0 && at.r <= g.r1)) gridSelect(at.r, 0, at.r, G.vc.length - 1);
    const items = [
      [t("切り取り（Ctrl+X）"), () => gridCopy(true)],
      [t("コピー（Ctrl+C）"), () => gridCopy(false)],
      [t("貼り付け（Ctrl+V）"), () => gridPaste()],
      [t("行をコピー"), () => gridCopyRows()],
      [t("コピーした行を上に挿入"), () => gridInsertCopied(false)],
      [t("コピーした行を下に挿入"), () => gridInsertCopied(true)],
      [t("上に行を挿入（Ctrl+Shift++）"), () => gridInsertAt(false)],
      [t("下に行を挿入"), () => gridInsertAt(true)],
      [t("行を複製"), gridDuplicateRows],
      [t("行を上へ移動（Alt+↑）"), () => gridMoveRows(-1)],
      [t("行を下へ移動（Alt+↓）"), () => gridMoveRows(1)],
      [t("行を削除（Ctrl+－）"), gridDeleteRows],
      [t("セルを空にする（Delete）"), gridClear],
      [t("上の値を下へコピー（Ctrl+D）"), () => gridFillDown(false)],
      [t("左の値を右へコピー（Ctrl+R）"), () => gridFillDown(true)],
    ];
    showCtxMenu(items, e);
  });
  wrap.addEventListener("keydown", gridKey);
}
// The fill handle and the copy frame are placed in pixels: redrawn when the
// window changes size. A dialog closing gives the keys back to the table.
window.addEventListener("resize", () => { if (G && G.mounted && document.getElementById("g-wrap")) { gridFit(); gridPaintSel(); } });
document.addEventListener("modal-closed", () => {
  setTimeout(() => { if (gridOnScreen() && !G.edit && !document.querySelector(".g-findbar:not(.hidden) input:focus")) G.wrap.focus({ preventScroll: true }); }, 0);
});
document.addEventListener("mousemove", e => {
  if (!gridDrag || !G) return;
  if (gridDrag.mode === "rz") {
    const w = Math.max(40, Math.min(600, gridDrag.w + (e.clientX - gridDrag.x) / uiZoom()));
    const col = document.querySelectorAll("#g-table col")[gridDrag.c + 1];
    if (col) col.style.width = w + "px";
    gridDrag.nw = w;
    return;
  }
  const w = G.wrap.getBoundingClientRect();
  // Dragging past the edge scrolls, as in Excel.
  if (e.clientY > w.bottom - 16) G.wrap.scrollTop += 16;
  else if (e.clientY < w.top + 30) G.wrap.scrollTop -= 16;
  if (e.clientX > w.right - 16) G.wrap.scrollLeft += 24;
  else if (e.clientX < w.left + 50) G.wrap.scrollLeft -= 24;
  const at = gridCellAt(Math.min(Math.max(e.clientX, w.left + 50), w.right - 4), Math.min(Math.max(e.clientY, w.top + 32), w.bottom - 4)) || {};
  if (gridDrag.mode === "fill") {
    // Below the last row the fill goes on into new rows, as in Excel.
    const last = G.tds.length && G.tds[G.tds.length - 1][0];
    if (last && gridDrag.g.r1 === G.view.length - 1 && !G.sort.key) {
      const lr = last.getBoundingClientRect();
      if (e.clientY > lr.bottom) {
        const extra = Math.min(500, Math.ceil((e.clientY - lr.bottom) / Math.max(lr.height, 1)));
        const ft = { dir: "down", t: { r0: gridDrag.g.r1 + 1, r1: gridDrag.g.r1 + extra, c0: gridDrag.g.c0, c1: gridDrag.g.c1 } };
        gridDrag.ft = ft;
        gridPaintSel(ft.t);
        gridFillHint(t("下に {n} 行を追加して埋めます", { n: extra }));
        return;
      }
    }
    gridFillHint("");
    if (at.r == null || at.c == null) return;
    const ft = gridFillTarget(gridDrag.g, at.r, at.c);
    gridDrag.ft = ft;
    gridPaintSel(ft ? ft.t : null);
    return;
  }
  if (at.r == null && at.c == null) return;
  if (gridDrag.mode === "cell" && at.r != null && at.c != null) { G.sel.fr = at.r; G.sel.fc = at.c; }
  else if (gridDrag.mode === "row" && at.r != null) G.sel.fr = at.r;
  else if (gridDrag.mode === "col" && at.c != null) G.sel.fc = at.c;
  else return;
  gridPaintSel();
});
document.addEventListener("mouseup", e => {
  if (!gridDrag) return;
  const d = gridDrag;
  gridDrag = null;
  if (d.mode === "rz" && G) {
    if (d.nw) gridSetColW(G.vc[d.c].key, d.nw);
    gridPaintSel();
    return;
  }
  if (d.mode === "fill" && G) {
    gridFillHint("");
    if (d.ft) gridFill(d.g, d.ft, e.ctrlKey || e.metaKey);
    else gridPaintSel();
  }
});
// While the table is open, keys that would reload the page or open the
// browser's own find bar are the table's.
document.addEventListener("keydown", e => {
  if (!gridOnScreen()) return;
  if ((e.ctrlKey || e.metaKey) && ["r", "f", "h", "p"].includes(e.key.toLowerCase()) && !e.target.closest("#g-wrap")) {
    e.preventDefault();
    if (e.key.toLowerCase() === "f" || e.key.toLowerCase() === "h") gridFind(e.key.toLowerCase() === "h");
  }
  if (e.key === "F5") e.preventDefault();
}, true);

// gridJumpTarget is where Ctrl+arrow lands, as in Excel: from a filled cell
// with a filled neighbour, the last filled cell of that run; otherwise the
// next filled cell, or the edge of the table.
function gridJumpTarget(r, c, dr, dc) {
  const R = G.view.length - 1, C = G.vc.length - 1;
  const inside = (y, x) => y >= 0 && y <= R && x >= 0 && x <= C;
  const filled = (y, x) => !!(gridRowAt(y).cells[G.vc[x].key] || "");
  if (!inside(r + dr, c + dc)) return [r, c];
  if (filled(r, c) && filled(r + dr, c + dc)) {
    while (inside(r + dr, c + dc) && filled(r + dr, c + dc)) { r += dr; c += dc; }
    return [r, c];
  }
  r += dr; c += dc;
  while (inside(r + dr, c + dc) && !filled(r, c)) { r += dr; c += dc; }
  return [r, c];
}

function gridKey(e) {
  if (G.edit || !gridOnScreen()) return;
  const k = e.key, ctrl = e.ctrlKey || e.metaKey, lk = k.toLowerCase();
  const R = G.view.length - 1, C = G.vc.length - 1;
  const done = () => { e.preventDefault(); e.stopPropagation(); };
  if (ctrl) {
    if (lk === "c") { done(); gridCopy(false); return; }
    if (lk === "x") { done(); gridCopy(true); return; }
    if (lk === "v") { done(); gridPaste(); return; }
    if (lk === "z" && e.shiftKey) { done(); gridUndo(true); return; }
    if (lk === "z") { done(); gridUndo(false); return; }
    if (lk === "y") { done(); gridUndo(true); return; }
    if (lk === "d") { done(); gridFillDown(false); return; }
    if (lk === "r") { done(); gridFillDown(true); return; }
    if (lk === "a") { done(); gridSelect(0, 0, R, C); return; }
    if (lk === "f") { done(); gridFind(false); return; }
    if (lk === "h") { done(); gridFind(true); return; }
    if (lk === "s") { done(); gridSave().catch(err => toast(t("保存失敗") + ": " + terr(err), "err")); return; }
    // Ctrl+Shift++ with rows copied inserts them, as Excel does.
    if (k === "+" || k === "=" || k === ";") { done(); if (e.shiftKey && G.clip && G.clip.rows) gridInsertCopied(false); else gridInsertAt(false); return; }
    if (k === " ") { done(); gridSelect(0, G.sel.ac, G.view.length - 1, G.sel.fc); return; }
    if (k === "-") { done(); gridDeleteRows(); return; }
    if (k === "Home") { done(); e.shiftKey ? gridMove(-G.sel.fr, -G.sel.fc, true) : gridSelect(0, 0); return; }
    if (k === "End") {
      done();
      let last = 0;
      G.view.forEach((i, r) => { if (!gridIsBlank(G.rows[i])) last = r; });
      e.shiftKey ? gridMove(last - G.sel.fr, C - G.sel.fc, true) : gridSelect(last, C);
      return;
    }
    if (GRID_ARROWS[k]) {
      done();
      const [dr, dc] = GRID_ARROWS[k];
      const [tr, tc] = gridJumpTarget(G.sel.fr, G.sel.fc, dr, dc);
      gridMove(tr - G.sel.fr, tc - G.sel.fc, e.shiftKey);
      return;
    }
    return;
  }
  if (e.altKey && (k === "ArrowUp" || k === "ArrowDown")) { done(); gridMoveRows(k === "ArrowUp" ? -1 : 1); return; }
  if (k === " " && e.shiftKey) { done(); gridSelect(G.sel.ar, 0, G.sel.fr, G.vc.length - 1); return; }
  const arrows = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] };
  if (arrows[k]) { done(); gridMove(arrows[k][0], arrows[k][1], e.shiftKey); return; }
  if (k === "Tab") { done(); gridTab(e.shiftKey); return; }
  if (k === "Enter") { done(); gridEnterDown(e.shiftKey); return; }
  if (k === "PageDown") { done(); gridMove(20, 0, e.shiftKey); return; }
  if (k === "PageUp") { done(); gridMove(-20, 0, e.shiftKey); return; }
  if (k === "Home") { done(); gridMove(0, -G.sel.fc, e.shiftKey); return; }
  if (k === "End") { done(); gridMove(0, C - G.sel.fc, e.shiftKey); return; }
  if (k === "F2") { done(); gridBeginEdit(null); return; }
  if ((k === " " || k === "F4") && !e.shiftKey && gridChoices(G.vc[G.sel.fc])) { done(); gridOpenList(); return; }
  if (k === "Delete") { done(); gridClear(); return; }
  if (k === "Backspace") { done(); gridBeginEdit(""); return; }
  if (k === "Escape") {
    done();
    // A cut not pasted yet is forgotten, as in Excel; said, since the cells
    // were not emptied and nothing else shows it.
    if (G.clip && G.clip.cut) toast(t("切り取りを取り消しました（セルの内容はそのままです）"), "ok");
    G.clip = null; gridSelect(G.sel.fr, G.sel.fc); return;
  }
  // Typing starts editing: the editor takes the focus during this keydown,
  // so the key itself (or the IME's composition, key "Process") lands in it.
  if ((k.length === 1 && !e.altKey) || k === "Process") { e.stopPropagation(); gridBeginEdit(""); return; }
}
