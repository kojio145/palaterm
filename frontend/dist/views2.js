// Command sets, Run, Log Settings, and OS Types tabs.
// User-visible strings are Japanese source text wrapped in t() (see i18n.js).

// ---- Command sets tab ----
function renderCommands() {
  const root = document.getElementById("tab-commands");
  // 変数の取り込み設定 and its rule editor (fillrule.js) show in the tab in
  // place of the sets.
  if (FR.view === "edit" && FR.rule) { frRenderEdit(root); return; }
  if (FR.view === "list") { frRenderList(root); return; }
  // Sort / filter (display only; see listView in app.js). The text box
  // also searches the commands themselves, so "show arp" finds every set
  // that runs it.
  const LV = "commands";
  const focus = listViewFocus();
  const sets = INV.commandSets || [];
  // A set window started hidden ahead of View, so it opens at once (the
  // backend keeps just one while this tab is shown, and this is a no-op
  // while it has one; nothing while there are no sets). switchTab drops it
  // on leaving the tab; a redraw after that (unlock, a save) asks again.
  if (sets.length) App().PrewarmCommandSetWindow().catch(() => {});
  const visible = listViewApply(LV, sets,
    s => [s.name, ...(s.commands || []).map(c => c.text)],
    (s, k) => k === "count" ? (s.commands || []).length : s.name);
  const rows = visible.map(s => `
    <tr data-key="${esc(s.name)}">
      ${listViewDragCell(LV)}
      <td><div class="clip" data-tip="${esc(s.name)}"><b>${esc(s.name)}</b></div>${s.fill ? `<div class="clip muted cs-setfill" data-tip="${esc(t("一覧ファイル: {f}（{n} 台分・{d} に読み込み）", { f: s.fill.file, n: (s.fill.devices || []).length, d: s.fill.read }))}">📄 ${esc(s.fill.file)} · ${(s.fill.items || []).map(fillChip).join(" ")}</div>` : ""}</td>
      <td>${esc(t("{n} コマンド", { n: (s.commands || []).length }))}${s.pauseOff ? `<br><span class="muted" style="font-size:11px" data-tip="${esc(t("「待機秒を使う」がオフのセットです（プロンプトが出たらすぐ次のコマンド）"))}">${esc(t("待機秒なし"))}</span>` : ""}</td>
      <td class="mono muted cs-preview" data-view="${esc(s.name)}" style="cursor:pointer"><div class="clip" data-tip="${esc(t("クリックで別窓に表示（「表示」と同じ）") + "\n\n" + (s.commands || []).map(c => c.text).join("\n"))}">${esc((s.commands || []).slice(0, 3).map(c => c.text).join("  /  "))}${(s.commands || []).length > 3 ? " …" : ""}</div></td>
      <td class="ops"><div class="ops-btns">
        <button class="btn sm act-view" data-view="${esc(s.name)}" data-tip="${esc(t("読み取り専用の別窓で開きます（端末窓の横に置いて見ながら打てます）"))}">${esc(LANG === "ja" ? "表示" : t("コマンドセット:表示"))}</button>
        <button class="btn sm act-edit" data-edit="${esc(s.name)}">${esc(t("編集"))}</button>
        <button class="btn sm act-copy" data-copy="${esc(s.name)}">${esc(t("複製"))}</button>
        <button class="btn sm act-del" data-del="${esc(s.name)}">${esc(t("削除"))}</button>
      </div></td>
    </tr>`).join("");

  renderListTab(root, `
    <div class="page-head">
      <div><div class="page-title">${esc(LANG === "ja" ? "コマンドセット一覧" : t("メニュー:コマンドセット"))}</div>
        <div class="page-sub">${esc(t("機器ごとに割り当てて一括実行するコマンド群"))}${hintI(t("書き出しは「機器一覧」の一式書き出し（グループ単位、または全機器）に含まれます。ここの「セットの読み込み」は 1 ファイル（CSV / 旧 .list）だけを読み込みます"))}</div></div>
      <div class="row-inline">
        <button class="btn" style="margin-right:18px" id="fr-open" data-tip="${esc(t("一覧ファイル（Excel・CSV など）の値を、機器ごとに変数としてコマンドに入れます。どの列をどの変数にするかは、ルールで決めます"))}">${esc(t("変数の取り込み設定"))}</button>
        <button class="btn" id="cs-imp" data-tip="${esc(t("コマンドセット 1 ファイル（CSV / 旧 .list）を読み込みます"))}">${esc(t("セットの読み込み"))}</button>
        <button class="btn primary" id="add-set">${esc(t("＋ セットを追加"))}</button>
      </div>
    </div>
    ${sets.length ? listViewBar(LV, t("絞り込み（セット名・コマンド）")) : ""}
    <div class="panel scrollx cs-scroll">
      ${sets.length === 0
        ? `<div class="empty">${esc(t("コマンドセットがありません。"))}</div>`
        : visible.length === 0 ? `<div class="empty">${esc(t("絞り込みに一致するコマンドセットがありません"))}</div>`
        : `<table class="fixed" data-colw="commands"><thead><tr><th style="width:30px"></th>${listViewTh(LV, "name", t("名前"), "width:260px")}${listViewTh(LV, "count", t("コマンド数"), "width:120px")}<th>${esc(t("プレビュー"))}</th><th style="width:250px"></th></tr></thead>
           <tbody id="cs-body">${rows}</tbody></table>`}
    </div>`, [listView(LV)]);
  listViewWire(LV, root, renderCommands, focus);
  wireColResize(root);
  root.querySelector("#fr-open").onclick = () => frShow("list");

  if (!listViewActive(LV)) wireRowReorder(root.querySelector("#cs-body"), async order => {
    try { await App().ReorderCommandSets(order); await refreshInventory(); }
    catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); await refreshInventory(); }
  });
  document.getElementById("add-set").onclick = () => editCommandSet(null);
  document.getElementById("cs-imp").onclick = async () => {
    try {
      const res = await importOneFile(() => App().ImportCommandSetFile(), t("コマンドセット"));
      if (res) { await refreshInventory(); toast(res.same ? t("「{n}」は同じ内容で登録済みです", { n: res.name }) : t("「{n}」を読み込みました", { n: res.name }), "ok"); }
    } catch (e) { toast(t("読み込み失敗") + ": " + terr(e), "err"); }
  };
  // 表示 (and a click on the preview): the set in a read-only window of its
  // own; the same set again brings that window to the front. The button and
  // the cell by their classes — never every [data-view] in the tab.
  root.querySelectorAll(".act-view, .cs-preview").forEach(b => b.onclick = () =>
    App().OpenCommandSetWindow(b.dataset.view).catch(e => toast(t("開けませんでした") + ": " + terr(e), "err")));
  root.querySelectorAll("[data-edit]").forEach(b => b.onclick = () =>
    editCommandSet(INV.commandSets.find(s => s.name === b.dataset.edit)));
  root.querySelectorAll("[data-copy]").forEach(b => b.onclick = () => {
    // As a device's 複製: a new, unsaved set filled from the source (its
    // name with _copy) — nothing exists until 保存, so キャンセル leaves no
    // "backup_copy" behind in the list. The list the source read goes with
    // it (fillFrom: taken from the vault on 保存).
    const src = (INV.commandSets || []).find(s => s.name === b.dataset.copy);
    if (!src) return;
    const taken = new Set((INV.commandSets || []).map(s => s.name));
    let nm = src.name + "_copy";
    for (let i = 2; taken.has(nm); i++) nm = `${src.name}_copy${i}`;
    editCommandSet(null, { ...JSON.parse(JSON.stringify(src)), name: nm, fillFrom: src.fill ? src.name : "" });
    const inp = document.getElementById("s-name"); if (inp) { inp.focus(); inp.select(); }
  });
  root.querySelectorAll("[data-del]").forEach(b => b.onclick = async () => {
    // The devices on this set are named: deleting it leaves them with a
    // set that no longer exists (they then only log in).
    const users = (INV.devices || []).filter(d => d.commandSet === b.dataset.del);
    const note = users.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("⚠ このセットを割り当てている機器が {n} 台あります。削除すると、その機器はコマンドセット未割り当て（ログインのみ）になります: {list}", { n: users.length, list: users.slice(0, 10).map(d => d.name).join(", ") + (users.length > 10 ? " …" : "") }))}</span>` : "";
    if (!(await uiConfirm({ title: t("コマンドセットを削除"), message: t("コマンドセット「<b>{n}</b>」を削除しますか？", { n: esc(b.dataset.del) }) + note, okLabel: t("削除"), danger: true }))) return;
    try { await App().DeleteCommandSet(b.dataset.del); await refreshInventory(); toast(t("削除しました"), "ok"); }
    catch (e) { toast(t("削除失敗") + ": " + terr(e), "err"); }
  });
}

// The small window of まとめて追加: a text box over the set editor (the
// editor is itself the modal, so this sits on top of it rather than
// replacing it). onAdd receives the non-empty lines, trimmed.
function bulkCommandsDialog(onAdd) {
  const ov = h(`<div class="sub-overlay">
    <div class="sub-modal">
      <h3>${esc(t("コマンドをまとめて追加"))}</h3>
      <div class="muted" style="font-size:12px;margin:-8px 0 10px">${esc(t("1 行に 1 コマンドを入力してください。待ち方は「全行の待ち方」のとおりで追加されます（追加後に行ごとに変えられます）。空行は無視します。"))}</div>
      <div class="field" style="margin:0"><textarea id="bulk-text" style="min-height:220px" placeholder="${esc(t("例: show version"))}"></textarea></div>
      <div class="modal-actions">
        <span class="muted" style="font-size:12px;margin-right:auto;align-self:center">${esc(t("Ctrl+Enter で追加 / Esc で閉じる"))}</span>
        <button class="btn" id="bulk-cancel" type="button">${esc(t("キャンセル"))}</button>
        <button class="btn primary" id="bulk-ok" type="button">${esc(t("追加"))}</button>
      </div>
    </div>
  </div>`);
  document.body.appendChild(ov);
  const ta = ov.querySelector("#bulk-text");
  const close = () => ov.remove();
  const ok = () => {
    const lines = ta.value.split(/\r\n|\r|\n/).map(l => l.trim()).filter(l => l);
    if (!lines.length) { toast(t("コマンドを入力してください"), "err"); ta.focus(); return; }
    close();
    onAdd(lines);
  };
  ov.querySelector("#bulk-cancel").onclick = close;
  ov.querySelector("#bulk-ok").onclick = ok;
  // On the window, not the text box alone: Esc (and Ctrl+Enter) work with
  // the focus on a button too (the page's own Esc handler leaves a small
  // window to itself, so Esc used to do nothing there).
  ov.addEventListener("keydown", e => {
    if (e.key === "Enter" && e.ctrlKey) { e.preventDefault(); ok(); }
    else if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); }
  });
  ta.focus();
}

// editCommandSet edits set, or adds a new one (filled from tpl for 複製).
// opts.link: the list dialog opens at once (a new set saved to read one);
// opts.fresh: the set was made a moment ago, so キャンセル asks whether to
// keep it when it still has no commands.
// 全行の待ち方 (s.default) is what a new row gets and what a row shows as
// 全行どおり. Every row keeps its own wait and pauses, and the run reads only
// those: a row equal to the default is shown in italics and follows it
// when it is changed, a row that differs keeps its own value (bold, ↺
// puts the default back). A set saved before has no default: the 1 second
// a new row always got, so its rows show as they were and run as before.
function editCommandSet(set, tpl, opts = {}) {
  const s = set || tpl || { name: "", commands: [] };
  // 複製 of a set that read a list: the copy gets the same values on 保存
  // (✕ 外す in the band drops them from the copy).
  let copyFrom = !set && tpl && tpl.fill && tpl.fillFrom ? tpl.fillFrom : "";
  const d0 = s.default || {};
  let def = { wait: (d0.wait || "").trim(), pauseSec: d0.pauseSec ?? 1, serialSec: d0.serialSec ?? 1 };
  const blank = (text = "") => ({ text, pauseSec: def.pauseSec, serialSec: def.serialSec, wait: def.wait });
  let cmds = (s.commands || []).map(c => ({
    text: c.text || "", pauseSec: c.pauseSec ?? 1, serialSec: c.serialSec ?? 1, wait: c.wait || "",
  }));
  if (cmds.length === 0) cmds = [blank()];
  const KEYS = [["c-wait", "wait"], ["c-pause", "pauseSec"], ["c-spause", "serialSec"]];
  const isDef = (k, v) => k === "wait" ? String(v || "").trim() === def.wait : v === def[k];
  const allDef = c => KEYS.every(([, k]) => isDef(k, c[k]));
  // 「# のあと 1 秒」: a row's wait as words (chips, the merge button).
  const waitWords = c => t("{w} のあと {n} 秒", { w: (c.wait || "").trim() || t("（プロンプト）"), n: c.pauseSec })
    + (c.serialSec !== c.pauseSec ? t("（シリアル {n} 秒）", { n: c.serialSec }) : "");
  const secIn = (id, v, extra = "") => `<input id="${id}" type="number" min="0" style="width:56px" value="${esc(String(v))}" ${extra}>`;

  const node = h(`<div>
    <h3>${esc(set ? t("コマンドセットを編集") : t("コマンドセットを追加"))}</h3>
    <div class="cs-l1">
      <label for="s-name">${esc(t("セット名"))} <span class="req">${esc(t("必須"))}</span></label>
      <input id="s-name" value="${esc(s.name)}" ${set ? `data-tip="${esc(t("名前を変えると、このセットを割り当てている機器もそのまま新しい名前を使います"))}"` : ""}>
      <span class="cmd-mode" data-tip="${esc(t("行ごとに設定: 1 行ずつ待ち方を決められる表です。テキストで書く: メモ帳のように全体を 1 枚で書けます（右の欄で行ごとの待ち方も変えられます）"))}"><button type="button" data-cmode="table">${esc(t("行ごとに設定"))}</button><button type="button" data-cmode="text">${esc(t("テキストで書く"))}</button></span>
      <label class="cs-usepause" data-tip="${esc(t("オフにすると、このセットの全コマンドで待機秒を使わず、プロンプト（または「待つ文字列」）が出たらすぐ次のコマンドを送ります。待機秒の値は残るので、オンに戻せば元どおりです"))}"><input type="checkbox" id="s-usepause" style="width:auto" ${s.pauseOff ? "" : "checked"}> ${esc(t("待機秒を使う ⓘ"))}</label>
    </div>
    <div class="cs-l2">
      <b>${esc(t("全行の待ち方"))}</b>${hintI(t("各コマンドのあと、機器の今の行がこの「待つ文字列」で終わったら（空欄なら OS タイプのプロンプトが出たら）、さらに指定の秒だけ待って次のコマンドを送ります（0 秒なら出たらすぐ次へ）。新しい行はこの値で入ります。この値どおりの行（斜体）はここを変えると一緒に変わり、行ごとに変えた値（太字）はそのまま残ります"))}
      <span>${esc(t("待つ文字列"))}</span><input id="s-dwait" class="mono" style="width:110px" value="${esc(def.wait)}" placeholder="${esc(t("（プロンプト）"))}">
      <span>${esc(t("待機(リモート)"))}</span>${secIn("s-dpause", def.pauseSec)}<span>${esc(t("秒"))}</span>
      <span>${esc(t("待機(シリアル)"))}</span>${secIn("s-dspause", def.serialSec)}<span>${esc(t("秒"))}</span>
      <span id="s-merge"></span>
      <span style="flex:1"></span>
      <button class="btn sm" type="button" id="s-xls">${esc(t("＋ 一覧ファイルから変数の値を読み込む…"))}</button>
    </div>
    <div id="fill-band"></div>
    <div id="cmd-table-wrap">
    <div class="scroll"><table class="cs-table fixed" style="margin-top:6px">
      <colgroup><col style="width:34px"><col style="width:26px"><col style="width:38px"><col><col style="width:170px"><col style="width:110px"><col style="width:110px"><col style="width:84px"></colgroup>
      <thead>
        <tr id="cs-head"><th><input type="checkbox" class="cs-all" data-guard-skip style="width:auto" data-tip="${esc(t("すべての行を選ぶ（選ぶと、見出しが選んだ行の待ち方をまとめて変える欄になります）"))}"></th>
          <th></th><th>#</th><th>${esc(t("コマンド"))}</th>
          <th><span data-tip="${esc(t("このコマンドのあと、機器の今の行がこの文字列で終わったら次のコマンドを送ります（例: (config)#）。文字そのまま・行末で一致（行の途中に出ただけでは待ち続けます）。空欄なら OS タイプのプロンプト（コマンド完了の目印）を待ちます"))}">${esc(t("待つ文字列（任意） ⓘ"))}</span></th>
          <th>${esc(t("待機(リモート)"))}</th><th>${esc(t("待機(シリアル)"))}</th><th></th></tr>
        <tr id="cs-bulk" class="hidden"><th><input type="checkbox" class="cs-all" data-guard-skip style="width:auto" checked data-tip="${esc(t("選択を外す"))}"></th>
          <th colspan="7"><div class="cs-bulkbar">
            <b id="cs-bn"></b>
            <span>${esc(t("待つ文字列"))}</span><input id="bk-wait" class="mono" data-guard-skip style="width:100px" placeholder="${esc(t("（変えない）"))}">
            <button class="btn sm" type="button" id="bk-blank" data-tip="${esc(t("選んだ行の待つ文字列を空欄にします（OS タイプのプロンプトを待ちます）"))}">${esc(t("空欄に"))}</button>
            <span>${esc(t("待機(リモート)"))}</span><input id="bk-pause" type="number" min="0" data-guard-skip style="width:50px" placeholder="－"><span>${esc(t("秒"))}</span>
            <span>${esc(t("待機(シリアル)"))}</span><input id="bk-spause" type="number" min="0" data-guard-skip style="width:50px" placeholder="－"><span>${esc(t("秒"))}</span>
            <button class="btn sm primary" type="button" id="bk-set">${esc(t("選んだ行に入れる"))}</button>
            <button class="btn sm" type="button" id="bk-def" data-tip="${esc(t("全行の待ち方に戻す"))}">${esc(t("↺ 戻す"))}</button>
            <button class="btn sm act-del" type="button" id="bk-del">${esc(t("削除"))}</button>
          </div></th></tr>
      </thead>
      <tbody id="cmd-rows"></tbody>
    </table></div>
    <button class="btn sm" id="add-cmd" type="button" style="margin-top:8px">${esc(t("＋ 行を追加"))}</button>
    <button class="btn sm" id="bulk-cmd" type="button" style="margin-top:8px" data-tip="${esc(t("複数のコマンドを 1 行 1 コマンドで入力して一度に追加します（待ち方は「全行の待ち方」のとおり）"))}">${esc(t("＋ まとめて追加…"))}</button>
    </div>
    <div id="cmd-text-wrap" class="hidden">
      <div class="cmd-textwrap"><div class="cmd-gutter" id="cmd-gutter"></div><textarea class="cmd-text" id="cmd-text" spellcheck="false" wrap="off" data-guard-skip placeholder="${esc(t("例: show version"))}"></textarea><div class="cmd-waits" id="cmd-waits"></div></div>
    </div>
    <div class="muted" style="font-size:12px;margin-top:6px"><span class="cmd-tablenote">${esc(t("斜体＝全行の待ち方どおり　太字＝その行だけの値（↺ で戻す）"))}　${esc(t("複数行の貼り付け"))}${hintI(t("貼り付けは「行を追加」後の各コマンド欄へ。複数行をまとめて貼るとその行数ぶん自動で分割されます。"))}</span><span class="cmd-textnote hidden">${esc(t("1 行に 1 コマンド。右の「全行どおり」を押すと、その行だけ待ち方を変えられます"))}</span>　${esc(t("キー札（制御キー）"))}${hintI(t("書けるキー札: {ctrl+a}〜{ctrl+z} {ctrl+[} {ctrl+\\} {ctrl+]} {ctrl+^} {ctrl+_} {esc} {tab} {enter} {break}（大文字小文字は区別しません）。例: 設定モードを抜ける {ctrl+z}、止まらないコマンドを止める {ctrl+c}、Cisco の ping を抜ける {ctrl+^}x。キー札を含む行は改行を付けずにそのまま送るので、改行も送るなら行末に {enter} を書きます。{break} はシリアルのブレーク信号です。使えない札（{ctrl+1} など）は保存時に止まります"))}</div>
    <div class="modal-actions">
      <button class="btn" id="cancel">${esc(t("キャンセル"))}</button>
      <button class="btn primary" id="save" data-tip="Ctrl+Enter">${esc(t("保存"))}</button>
    </div>
  </div>`);
  openModal(node, "set-edit");

  const tbody = node.querySelector("#cmd-rows");
  function collect() {
    const rows = tbody.querySelectorAll("tr");
    const arr = [];
    rows.forEach(r => arr.push({
      text: r.querySelector(".c-text").value,
      pauseSec: parseInt(r.querySelector(".c-pause").value, 10) || 0,
      serialSec: parseInt(r.querySelector(".c-spause").value, 10) || 0,
      wait: r.querySelector(".c-wait").value,
    }));
    return arr;
  }
  const cellVal = (inp, k) => k === "wait" ? inp.value : (parseInt(inp.value, 10) || 0);
  // A row's fields in italics (the default) or bold with ↺ (its own).
  function markRow(tr) {
    KEYS.forEach(([cls, k]) => {
      const inp = tr.querySelector("." + cls), own = !isDef(k, cellVal(inp, k));
      inp.classList.toggle("inh", !own);
      inp.classList.toggle("ovr", own);
      tr.querySelector(`[data-rs="${k}"]`).classList.toggle("hidden", !own);
    });
  }
  // 待機秒を使う off: the pause fields stay (their values are kept) but
  // are greyed out, since the run ignores them.
  const usePause = node.querySelector("#s-usepause");
  function syncPause() {
    tbody.querySelectorAll(".c-pause, .c-spause").forEach(inp => {
      inp.disabled = !usePause.checked;
      inp.dataset.tip = usePause.checked ? "" : t("「待機秒を使う」がオフのため使いません");
    });
  }
  usePause.onchange = syncPause;
  const cell = (cls, k, v, extra) => `<div class="c-cell"><input class="${cls}${k === "wait" ? " mono" : ""}" ${extra} value="${esc(String(v))}">`
    + `<button class="c-rs hidden" type="button" data-rs="${k}" tabindex="-1" data-tip="${esc(t("全行の待ち方に戻す"))}">↺</button>`
    + `<span class="c-fill" data-fill="${cls}" data-tip="${esc(t("上下へドラッグすると、この値をほかの行にも入れます"))}"></span></div>`;
  function render() {
    tbody.innerHTML = cmds.map((c, i) => `
      <tr data-key="${i}" class="${FILL_MARK_RE.test(c.text) ? "cmd-rep" : ""}">
        <td><input type="checkbox" class="c-sel" data-guard-skip style="width:auto"></td>
        <td class="drag-handle" data-tip="${dragHandleTip()}">⠿</td>
        <td class="muted">${i + 1}</td>
        <td><input class="c-text mono" style="width:100%" value="${esc(c.text)}" placeholder="${esc(t("例: show running-config"))}"></td>
        <td>${cell("c-wait", "wait", c.wait || "", `placeholder="${esc(t("（プロンプト）"))}"`)}</td>
        <td>${cell("c-pause", "pauseSec", c.pauseSec, 'type="number"')}</td>
        <td>${cell("c-spause", "serialSec", c.serialSec, 'type="number"')}</td>
        <td style="white-space:nowrap">
          <button class="btn sm" type="button" data-ins="${i}" data-tip="${esc(t("この行の下に挿入"))}">＋</button>
          <button class="btn sm act-del" type="button" data-rm="${i}" data-tip="${esc(t("この行を削除"))}">×</button>
        </td>
      </tr>`).join("");
    tbody.querySelectorAll("tr").forEach(markRow);
    tbody.querySelectorAll("[data-rm]").forEach(btn => btn.onclick = () => {
      cmds = collect(); cmds.splice(parseInt(btn.dataset.rm, 10), 1);
      if (cmds.length === 0) cmds = [blank()];
      render();
    });
    // Insert a blank row directly below this one, and focus it. It takes
    // the seconds of the row above, as it always did.
    tbody.querySelectorAll("[data-ins]").forEach(btn => btn.onclick = () => {
      const i = parseInt(btn.dataset.ins, 10);
      cmds = collect();
      cmds.splice(i + 1, 0, { ...blank(), pauseSec: cmds[i].pauseSec, serialSec: cmds[i].serialSec });
      render();
      const inputs = tbody.querySelectorAll(".c-text");
      if (inputs[i + 1]) inputs[i + 1].focus();
    });
    // Enter in a command field opens the next row (the ＋ of this row), the
    // way a list is typed; Ctrl+Enter saves (app.js).
    tbody.querySelectorAll(".c-text").forEach((inp, i) => inp.addEventListener("keydown", e => {
      if (e.key !== "Enter" || e.ctrlKey || e.metaKey || e.isComposing) return;
      e.preventDefault();
      const ins = tbody.querySelector(`[data-ins="${i}"]`);
      if (ins) ins.click();
    }));
    // Multi-line paste in a command field splits into multiple rows.
    tbody.querySelectorAll(".c-text").forEach((inp, i) => inp.addEventListener("paste", e => {
      const txt = (e.clipboardData || window.clipboardData).getData("text");
      if (txt && txt.includes("\n")) {
        e.preventDefault();
        cmds = collect();
        const lines = txt.split("\n").map(l => l.trim()).filter(l => l);
        const add = lines.map(text => ({ ...blank(text), pauseSec: cmds[i].pauseSec, serialSec: cmds[i].serialSec }));
        // A row that holds a command keeps it: the pasted lines go in
        // below it (pasting over a typed row used to replace the row).
        if (cmds[i].text.trim()) cmds.splice(i + 1, 0, ...add); else cmds.splice(i, 1, ...add);
        render();
      }
    }));
    // Drag-reorder rows; collect() reads the new DOM order.
    wireRowReorder(tbody, () => { cmds = collect(); render(); });
    syncPause();
    syncSel();
    drawMerge();
    if (band) band.changed();
  }
  tbody.addEventListener("input", e => {
    const tr = e.target.closest("tr");
    if (!tr || e.target.classList.contains("c-sel")) return;
    markRow(tr);
    drawMerge();
    if (band) band.changed();
  });
  tbody.addEventListener("click", e => {
    const rs = e.target.closest("[data-rs]");
    if (!rs) return;
    const tr = rs.closest("tr"), cls = KEYS.find(([, k]) => k === rs.dataset.rs)[0];
    tr.querySelector("." + cls).value = def[rs.dataset.rs];
    markRow(tr);
    drawMerge();
  });

  // Rows chosen with their boxes: the head turns into the bar that sets
  // their wait (an empty field there leaves that value as it is).
  let lastSel = -1;
  const selBoxes = () => [...tbody.querySelectorAll(".c-sel")];
  const chosen = () => selBoxes().map((b, i) => b.checked ? i : -1).filter(i => i >= 0);
  function syncSel() {
    const n = chosen().length;
    selBoxes().forEach(b => b.closest("tr").classList.toggle("sel", b.checked));
    node.querySelector("#cs-head").classList.toggle("hidden", n > 0);
    node.querySelector("#cs-bulk").classList.toggle("hidden", n === 0);
    node.querySelector("#cs-bn").textContent = t("{n} 行を選択中", { n });
    node.querySelectorAll(".cs-all").forEach(b => { b.checked = n > 0; });
  }
  tbody.addEventListener("click", e => {
    const b = e.target.closest(".c-sel");
    if (!b) return;
    const boxes = selBoxes(), i = boxes.indexOf(b);
    if (e.shiftKey && lastSel >= 0 && lastSel < boxes.length) {
      for (let j = Math.min(lastSel, i); j <= Math.max(lastSel, i); j++) boxes[j].checked = b.checked;
    }
    lastSel = i;
    syncSel();
  });
  node.querySelectorAll(".cs-all").forEach(b => b.onchange = () => {
    const on = b.closest("#cs-head") ? b.checked : false;
    selBoxes().forEach(x => { x.checked = on; });
    syncSel();
  });
  const bulkRows = () => chosen().map(i => tbody.querySelectorAll("tr")[i]);
  node.querySelector("#bk-set").onclick = () => {
    const w = node.querySelector("#bk-wait"), p = node.querySelector("#bk-pause"), sp = node.querySelector("#bk-spause");
    for (const inp of [p, sp]) {
      if (inp.value !== "" && !(parseInt(inp.value, 10) >= 0)) { fieldError(inp, t("0 以上で入力")); return; }
    }
    if (w.value === "" && p.value === "" && sp.value === "") { toast(t("入れる値を入力してください"), "err"); w.focus(); return; }
    const rows = bulkRows();
    rows.forEach(tr => {
      if (w.value !== "") tr.querySelector(".c-wait").value = w.value.trim();
      if (p.value !== "") tr.querySelector(".c-pause").value = parseInt(p.value, 10);
      if (sp.value !== "") tr.querySelector(".c-spause").value = parseInt(sp.value, 10);
      markRow(tr);
    });
    drawMerge();
    toast(t("{n} 行に入れました", { n: rows.length }), "ok");
  };
  // 空欄に: the wait string of the chosen rows back to the prompt (an empty
  // field in the bar means "leave it", so it cannot say this).
  node.querySelector("#bk-blank").onclick = () => {
    const rows = bulkRows();
    rows.forEach(tr => { tr.querySelector(".c-wait").value = ""; markRow(tr); });
    drawMerge();
    toast(t("{n} 行の待つ文字列を空欄にしました", { n: rows.length }), "ok");
  };
  node.querySelector("#bk-def").onclick = () => {
    bulkRows().forEach(tr => { KEYS.forEach(([cls, k]) => { tr.querySelector("." + cls).value = def[k]; }); markRow(tr); });
    drawMerge();
  };
  node.querySelector("#bk-del").onclick = () => {
    const del = new Set(chosen());
    cmds = collect().filter((c, i) => !del.has(i));
    if (cmds.length === 0) cmds = [blank()];
    render();
  };

  // The fill handle (■ at a cell's corner, as in Excel): dragged up or
  // down, it puts the cell's value into the rows it passes over.
  tbody.addEventListener("mousedown", e => {
    const hd = e.target.closest(".c-fill");
    if (!hd || e.button !== 0) return;
    e.preventDefault();
    const rows = [...tbody.querySelectorAll("tr")];
    const from = rows.indexOf(hd.closest("tr")), cls = hd.dataset.fill;
    const val = rows[from].querySelector("." + cls).value;
    let to = from;
    const span = () => [Math.min(from, to), Math.max(from, to)];
    const paint = () => { const [a, b] = span(); rows.forEach((r, i) => r.classList.toggle("fill-sel", i >= a && i <= b)); };
    const move = ev => {
      const el = document.elementFromPoint(ev.clientX, ev.clientY);
      const tr = el && el.closest && el.closest("#cmd-rows tr");
      if (tr && rows.includes(tr)) { to = rows.indexOf(tr); paint(); }
    };
    const up = () => {
      document.removeEventListener("mousemove", move);
      document.removeEventListener("mouseup", up);
      const [a, b] = span();
      rows.forEach((r, i) => {
        r.classList.remove("fill-sel");
        if (i >= a && i <= b && i !== from) { r.querySelector("." + cls).value = val; markRow(r); }
      });
      drawMerge();
    };
    document.addEventListener("mousemove", move);
    document.addEventListener("mouseup", up);
    paint();
  });

  // テキストで書く: the commands as one text, a line a command (as a
  // notepad edits a file). A line whose text is unchanged keeps its wait
  // and pauses (matched in order among the lines of that text), and so
  // does a line that is a row edited (likeLine); a new line gets
  // 全行の待ち方. The column on the right shows each line's wait; a click
  // there changes that line's. The mode is remembered per PC.
  const ta = node.querySelector("#cmd-text"), gutter = node.querySelector("#cmd-gutter"), waitsCol = node.querySelector("#cmd-waits");
  let mode = "table";
  try { if (localStorage.getItem("palaterm_cmdset_textmode") === "1") mode = "text"; } catch (e) { }
  // likeLine: is the line a the row b with its text edited? The same
  // first word (or one the other begins with: sh / show), or most of the
  // letters the same (a typo put right). Another command written in a
  // row's place is not: it must not wait for what that row waited for.
  const likeLine = (a, b) => {
    a = a.trim().toLowerCase(); b = b.trim().toLowerCase();
    if (!a || !b) return false;
    const wa = a.split(/\s+/)[0], wb = b.split(/\s+/)[0];
    if (wa.startsWith(wb) || wb.startsWith(wa)) return true;
    let pre = 0, suf = 0;
    while (pre < a.length && pre < b.length && a[pre] === b[pre]) pre++;
    while (suf < a.length - pre && suf < b.length - pre && a[a.length - 1 - suf] === b[b.length - 1 - suf]) suf++;
    return (pre + suf) * 2 >= Math.max(a.length, b.length);
  };
  const textToCmds = (text, base) => {
    const pool = new Map();
    base.forEach((c, i) => { const k = c.text.trim(); if (!pool.has(k)) pool.set(k, []); pool.get(k).push(i); });
    const lines = text.split(/\r\n|\r|\n/);
    while (lines.length > 1 && !lines[lines.length - 1].trim()) lines.pop();
    // from[j]: the row line j was (-1: none of that text).
    const from = lines.map(l => { const q = pool.get(l.trim()); return q && q.length ? q.shift() : -1; });
    // A line whose text was edited matches no row. Between two lines that
    // do, such a line is the next row left over there that it is like
    // (likeLine), and keeps that row's wait; a line like none of them is
    // a new one (全行の待ち方), whatever the count of lines and rows.
    const used = new Set(from.filter(i => i >= 0));
    for (let j = 0; j < lines.length;) {
      if (from[j] >= 0) { j++; continue; }
      let e = j;
      while (e < lines.length && from[e] < 0) e++;
      const lo = j > 0 ? from[j - 1] : -1, hi = e < lines.length ? from[e] : base.length;
      const free = [];
      for (let i = lo + 1; i < hi; i++) if (!used.has(i)) free.push(i);
      for (let k = j, q0 = 0; k < e; k++) {
        const q = free.findIndex((i, n) => n >= q0 && likeLine(lines[k], base[i].text));
        if (q >= 0) { from[k] = free[q]; q0 = q + 1; }
      }
      j = e;
    }
    return lines.map((l, j) => from[j] >= 0 ? { ...base[from[j]], text: l } : blank(l));
  };
  const current = () => mode === "text" ? textToCmds(ta.value, cmds) : collect();
  const drawGutter = () => {
    const lines = ta.value.split(/\r\n|\r|\n/);
    gutter.innerHTML = lines.map((l, i) => FILL_MARK_RE.test(l) ? `<span class="rep">${i + 1}</span>` : String(i + 1)).join("\n");
    gutter.scrollTop = ta.scrollTop;
  };
  const drawWaits = () => {
    const cur = textToCmds(ta.value, cmds);
    waitsCol.innerHTML = ta.value.split(/\r\n|\r|\n/).map((l, i) => {
      const c = cur[i];
      if (!l.trim() || !c) return `<div class="cw-l"></div>`;
      const own = !allDef(c);
      return `<div class="cw-l"><button type="button" class="cw-chip${own ? " ovr" : ""}" data-wl="${i}" tabindex="-1">${esc(own ? waitWords(c) : t("全行どおり"))}</button></div>`;
    }).join("");
    waitsCol.scrollTop = ta.scrollTop;
  };
  ta.addEventListener("scroll", () => { gutter.scrollTop = ta.scrollTop; waitsCol.scrollTop = ta.scrollTop; });
  ta.addEventListener("input", () => { drawGutter(); drawWaits(); drawMerge(); if (band) band.changed(); });
  // A line's own wait: a small window by its chip.
  waitsCol.addEventListener("mousedown", e => { if (e.target.closest("[data-wl]")) e.preventDefault(); });
  waitsCol.addEventListener("click", e => {
    const b = e.target.closest("[data-wl]");
    if (!b) return;
    cmds = textToCmds(ta.value, cmds);
    const i = +b.dataset.wl, c = cmds[i];
    if (c) linePop(b, i, c);
  });
  function linePop(chip, i, c) {
    const wrap = node.querySelector("#cmd-text-wrap");
    wrap.querySelectorAll(".cw-pop").forEach(p => p.remove());
    const pop = h(`<div class="cw-pop">
      <b>${esc(t("{n} 行目の待ち方", { n: i + 1 }))}</b>
      <div class="rw"><span>${esc(t("待つ文字列"))}</span><input class="mono" id="cwp-wait" style="width:120px" value="${esc(c.wait || "")}" placeholder="${esc(t("（プロンプト）"))}"></div>
      <div class="rw"><span>${esc(t("待機(リモート)"))}</span>${secIn("cwp-pause", c.pauseSec)}<span>${esc(t("秒"))}</span><span>${esc(t("待機(シリアル)"))}</span>${secIn("cwp-spause", c.serialSec)}<span>${esc(t("秒"))}</span></div>
      <div class="rw" style="justify-content:flex-end"><button class="btn sm" type="button" id="cwp-def">${esc(t("全行の待ち方に戻す"))}</button><button class="btn sm primary" type="button" id="cwp-ok">OK</button></div>
    </div>`);
    pop.querySelectorAll("input").forEach(x => { x.dataset.guardSkip = ""; });
    wrap.appendChild(pop);
    const wr = wrap.getBoundingClientRect(), cr = chip.getBoundingClientRect();
    pop.style.top = Math.max(0, Math.min(cr.bottom - wr.top + 4, wrap.clientHeight - pop.offsetHeight)) + "px";
    const close = () => { pop.remove(); document.removeEventListener("mousedown", away, true); ta.focus(); };
    const away = ev => { if (!pop.contains(ev.target)) close(); };
    setTimeout(() => document.addEventListener("mousedown", away, true));
    const done = vals => { Object.assign(c, vals); close(); drawWaits(); drawMerge(); };
    pop.querySelector("#cwp-def").onclick = () => done({ wait: def.wait, pauseSec: def.pauseSec, serialSec: def.serialSec });
    pop.querySelector("#cwp-ok").onclick = () => {
      const p = pop.querySelector("#cwp-pause"), sp = pop.querySelector("#cwp-spause");
      for (const inp of [p, sp]) if (!(parseInt(inp.value || "0", 10) >= 0)) { fieldError(inp, t("0 以上で入力")); return; }
      done({ wait: pop.querySelector("#cwp-wait").value.trim(), pauseSec: parseInt(p.value, 10) || 0, serialSec: parseInt(sp.value, 10) || 0 });
    };
    // Enter is OK, Esc closes this window only (not the editor). Ctrl+Enter
    // goes on to 保存, which takes this window's values first (saveSet).
    pop.addEventListener("keydown", ev => {
      if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); close(); }
      else if (ev.key === "Enter" && !ev.isComposing && !ev.ctrlKey) { ev.preventDefault(); ev.stopPropagation(); pop.querySelector("#cwp-ok").click(); }
    });
    pop.querySelector("#cwp-wait").focus();
  }
  let modeSet = false;
  function setMode(m) {
    if (modeSet && m === mode) return;
    if (m === "text" && (mode !== "text" || !modeSet)) { cmds = collect(); ta.value = cmds.map(c => c.text).join("\n"); }
    else if (m === "table" && mode === "text" && modeSet) { cmds = textToCmds(ta.value, cmds); if (!cmds.length) cmds = [blank()]; render(); }
    mode = m;
    modeSet = true;
    try { localStorage.setItem("palaterm_cmdset_textmode", m === "text" ? "1" : "0"); } catch (e) { }
    node.querySelector("#cmd-table-wrap").classList.toggle("hidden", m === "text");
    node.querySelector(".cmd-tablenote").classList.toggle("hidden", m === "text");
    node.querySelector(".cmd-textnote").classList.toggle("hidden", m !== "text");
    node.querySelector("#cmd-text-wrap").classList.toggle("hidden", m !== "text");
    node.querySelectorAll("[data-cmode]").forEach(b => b.classList.toggle("on", b.dataset.cmode === m));
    if (m === "text") { drawGutter(); drawWaits(); }
  }
  node.querySelectorAll("[data-cmode]").forEach(b => b.onclick = () => setMode(b.dataset.cmode));

  // 全行の待ち方: changed (on leaving the field, not per key — 1 → 15
  // would pass 1 and take the rows of 15 with it), the rows that showed it
  // take the new value; a row's own value stays.
  const dIn = { wait: node.querySelector("#s-dwait"), pauseSec: node.querySelector("#s-dpause"), serialSec: node.querySelector("#s-dspause") };
  const readDef = () => ({ wait: dIn.wait.value.trim(), pauseSec: parseInt(dIn.pauseSec.value, 10) || 0, serialSec: parseInt(dIn.serialSec.value, 10) || 0 });
  function setDefault(nd) {
    cmds = current();
    cmds.forEach(c => KEYS.forEach(([, k]) => { if (isDef(k, c[k])) c[k] = nd[k]; }));
    def = nd;
    KEYS.forEach(([, k]) => { dIn[k].value = nd[k]; });
    if (mode === "text") { drawWaits(); drawMerge(); } else render();
  }
  Object.values(dIn).forEach(inp => inp.addEventListener("change", () => {
    const nd = readDef();
    if (nd.pauseSec < 0 || nd.serialSec < 0) { fieldError(inp, t("0 以上で入力")); return; }
    if (KEYS.some(([, k]) => nd[k] !== def[k])) setDefault(nd);
  }));
  // 全行が同じ → 全行の待ち方にする: every row has one same wait other than the
  // default (a set from before the default, all its rows at 0 seconds);
  // the user makes it the default (nothing changes on its own).
  function drawMerge() {
    const box = node.querySelector("#s-merge");
    const rows = current().filter(c => c.text.trim());
    const r0 = rows[0];
    const same = rows.length > 1 && !allDef(r0) && rows.every(c => (c.wait || "").trim() === (r0.wait || "").trim() && c.pauseSec === r0.pauseSec && c.serialSec === r0.serialSec);
    box.innerHTML = same ? `<button class="btn sm" type="button" id="s-mergebtn" data-tip="${esc(t("全行の待ち方をこの値にします（各行の値は変わらないので、実行は今までどおりです）"))}">${esc(t("全行が「{w}」→ 全行の待ち方にする", { w: waitWords(r0) }))}</button>` : "";
    const b = box.querySelector("#s-mergebtn");
    if (b) b.onclick = () => setDefault({ wait: (r0.wait || "").trim(), pauseSec: r0.pauseSec, serialSec: r0.serialSec });
  }

  // The 変数 band (fillrule.js): the list linked to the saved set, the
  // {{name}} buttons (into the box last typed in, at its caret).
  let lastBox = null;
  node.addEventListener("focusin", e => { if (e.target === ta || e.target.classList.contains("c-text")) lastBox = e.target; });
  const insertText = text => {
    let el = lastBox && lastBox.isConnected && !lastBox.closest(".hidden") ? lastBox : null;
    if (!el) el = mode === "text" ? ta : [...tbody.querySelectorAll(".c-text")].pop();
    if (!el) return;
    el.focus();
    el.setRangeText(text, el.selectionStart, el.selectionEnd, "end");
    el.dispatchEvent(new Event("input", { bubbles: true }));
  };
  // ＋ 一覧ファイルから変数の値を読み込む…: a set that has read no list (one
  // that has shows its buttons in the band). The values are kept with the
  // saved set, so a new set is saved first — asked, then done here.
  const xls = node.querySelector("#s-xls");
  const xlsState = linked => {
    xls.classList.toggle("hidden", !!linked);
    xls.dataset.tip = set ? t("機器ごとに違う値（{{gateway}} などに入る値）を、一覧ファイル（Excel・CSV）から読み込みます")
      : t("このセットを保存してから、一覧ファイル（Excel・CSV）を読み込みます");
  };
  let band = null;
  render();
  band = fillEditorBand(node.querySelector("#fill-band"), set ? set.name : null, {
    insert: insertText, commands: () => current().map(c => ({ text: c.text })), linked: xlsState,
    copy: () => copyFrom ? { from: copyFrom, fill: tpl.fill } : null,
    dropCopy: () => { copyFrom = ""; },
  });
  xls.onclick = async () => {
    if (set) { band.link(); return; }
    // No rule yet: said before the set is saved for it, not after.
    if (!fillRules().length) { await fillPickRule(""); return; }
    if (!(await subConfirm(esc(t("読み込む前に、このセットを保存します。よろしいですか？")), t("保存して読み込む"), null, "primary"))) return;
    const name = await saveSet();
    if (!name) return;
    try { await refreshInventory(); } catch (e) { toast(t("読み込み失敗") + ": " + terr(e), "err"); closeModal(); return; }
    const cs = (INV.commandSets || []).find(x => x.name === name);
    if (cs) editCommandSet(cs, null, { link: true, fresh: true }); else closeModal();
  };
  setMode(mode);
  if (opts.link) band.link();

  node.querySelector("#add-cmd").onclick = () => {
    cmds = collect(); cmds.push(blank()); render();
  };
  // まとめて追加: one command per line, each with 全行の待ち方, appended
  // after the existing rows (a lone empty row is replaced instead).
  node.querySelector("#bulk-cmd").onclick = () => bulkCommandsDialog(lines => {
    cmds = collect().filter((c, i, all) => !(all.length === 1 && !c.text.trim()));
    cmds.push(...lines.map(text => blank(text)));
    render();
    toast(t("{n} 行を追加しました", { n: lines.length }), "ok");
  });
  // The text mode's line waits live in cmds, not in a field; nor does the
  // list a 複製 takes along.
  guardDiscard(node, "#cancel", () => [mode === "text" ? JSON.stringify(textToCmds(ta.value, cmds)) : null, copyFrom], async () => {
    // A set made a moment ago to read a list into (作って編集する, 保存して
    // 読み込む) is already saved: left without a command, the user is asked
    // whether to keep it (never deleted unasked).
    if (!opts.fresh || !set) return;
    const cs = (INV.commandSets || []).find(x => x.name === set.name);
    if (!cs || (cs.commands || []).length) return;
    if (!(await uiConfirm({ title: t("コマンドが空のセット"), message: t("コマンドセット「<b>{n}</b>」は作成済みですが、コマンドがまだありません。削除しますか？", { n: esc(set.name) }), okLabel: t("削除する"), cancelLabel: t("残す"), danger: true }))) return;
    try { await App().DeleteCommandSet(set.name); await refreshInventory(); toast(t("削除しました"), "ok"); }
    catch (e) { toast(t("削除失敗") + ": " + terr(e), "err"); }
  });
  // saveSet saves what the editor holds and resolves the saved name (null:
  // a check stopped it, or the save failed and said so).
  let saving = false;
  async function saveSet() {
    if (saving) return null;
    saving = true;
    try { return await saveSet1(); } finally { saving = false; }
  }
  async function saveSet1() {
    // A line's small window left open (Ctrl+Enter typed in it): its values
    // are taken as OK does; a value it refuses stops the save there.
    const pop = node.querySelector(".cw-pop");
    if (pop) { pop.querySelector("#cwp-ok").click(); if (node.querySelector(".cw-pop")) return null; }
    const name = node.querySelector("#s-name").value.trim();
    if (!name) { toast(t("セット名は必須です"), "err"); return null; }
    // "__adhoc__" and the like are the run tab's own markers.
    if (name.startsWith("__")) { fieldError(node.querySelector("#s-name"), t("「__」で始まる名前は使えません（内部の目印と重なります）")); return null; }
    // A negative pause runs as no pause: refused where it is typed, at the
    // field (only while the pauses are used — off, the fields are greyed).
    if (usePause.checked) {
      const bad = [dIn.pauseSec, dIn.serialSec].find(inp => parseInt(inp.value, 10) < 0);
      if (bad) { toast(t("全行の待ち方の秒がマイナスです（0 以上で指定してください）"), "err"); fieldError(bad, t("0 以上で入力")); return null; }
    }
    // 全行の待ち方 typed and saved with Ctrl+Enter: the field has not lost
    // the focus, so its change has not reached the rows that follow it.
    const nd = readDef();
    if (nd.pauseSec >= 0 && nd.serialSec >= 0 && KEYS.some(([, k]) => nd[k] !== def[k])) setDefault(nd);
    if (usePause.checked && mode === "table") {
      const rows = [...tbody.querySelectorAll("tr")];
      for (let i = 0; i < rows.length; i++) {
        if (!rows[i].querySelector(".c-text").value.trim()) continue;
        const bad = [...rows[i].querySelectorAll(".c-pause, .c-spause")].find(inp => parseInt(inp.value, 10) < 0);
        if (!bad) continue;
        toast(t("{n} 行目の待機秒がマイナスです（0 以上で指定してください）", { n: i + 1 }), "err");
        fieldError(bad, t("0 以上で入力"));
        return null;
      }
    }
    const commands = current().filter(c => c.text.trim().length > 0)
      .map(c => ({ text: c.text.trim(), pauseSec: c.pauseSec, serialSec: c.serialSec, wait: c.wait.trim() }));
    const payload = { name, commands, pauseOff: !usePause.checked, default: { ...def, ...readDef() } };
    let renamed = false;
    try {
      // An edited set may have been renamed: move it (and the devices that
      // use it) to the new name first, then save the commands under it.
      if (set && name !== set.name) {
        await App().RenameCommandSet(set.name, name);
        // The rename took: a save that fails after it must not rename once
        // more on the next try (「既にあります」 — the set could never be saved).
        set.name = name;
        renamed = true;
      }
      // A new set must not land on an existing name (SaveCommandSet replaces
      // by name: a typo of "backup" used to overwrite backup's 30 lines).
      if (set) await App().SaveCommandSet(payload);
      else await App().CreateCommandSetFrom(payload, copyFrom);
      return name;
    }
    catch (e) {
      toast(t("保存失敗") + ": " + terr(e), "err");
      // The list behind the editor shows the new name (the rename is saved).
      if (renamed) await refreshInventory().catch(() => {});
      return null;
    }
  }
  node.querySelector("#save").onclick = async () => {
    const name = await saveSet();
    if (!name) return;
    try { closeModal(); await refreshInventory(); }
    catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); return; }
    // A {{name}} the list read into the set does not have (a slip of the
    // hand, most often) is said now, not first at the run.
    const cs = (INV.commandSets || []).find(x => x.name === name);
    const miss = cs && cs.fill ? fillUnknownNames(cs) : [];
    if (miss.length) toast(t("保存しました。ただし「{v}」という変数はありません（読み込んだ変数: {l}）", { v: miss.join(t("」「")), l: (cs.fill.items || []).join(t("、")) }), "warn", { ms: 9000 });
    else toast(t("保存しました"), "ok");
  };
}

// ---- Run tab ----
let running = false;
// This PC's lid setting, read from Windows (never changed) when a run
// starts: a laptop whose lid sleeps it stops the run when closed, which the
// run tab says while the run goes. Screen lock does not stop it.
let runPower = null;
function runLidNote() {
  if (running && runPower === null) {
    runPower = {}; // asked once per run
    App().GetPowerInfo().then(p => { runPower = p || {}; if (running && document.querySelector("#tab-run.active")) renderRun(); }).catch(() => { });
  }
  if (!running || !runPower || !runPower.lidPresent) return "";
  const act = runPower.onAC === false ? runPower.lidActionDC : runPower.lidActionAC;
  if (act === 0) return "";
  return `<div class="warn-box" style="margin:-6px 0 14px">${esc(t("ⓘ この PC は、ふたを閉じるとスリープして実行が止まります。ふたは開けたままにしてください（画面ロックは大丈夫です）"))}</div>`;
}
// True between pressing ■ 中止 and the backend's run:done, so the button can
// say 中止中… and the completion toast can say what was stopped.
let cancelling = false;
// Devices the last run left unfinished: real failures plus the ones 中止 cut
// off or never started. Both can be re-run with one button. A row's ⚡ that
// failed is in too (fix the login, ⚡ it, then ↻ the lot — user decision
// 2026-11-07: as it always was). So is a row of the batch that failed (or
// was cut off) and then passed its ⚡ (realPending): its commands never ran
// (review 2026-12-04 2nd A-3).
function unfinishedNames() {
  return Object.keys(runState).filter(n => {
    const s = runState[n] || {};
    return ["error", "canceled"].includes(s.phase) || (s.realPending && s.phase === "done");
  });
}
// The backend's copy of the last batch (what an unlock puts back on the
// table) goes with the results it kept. Older builds have no such call.
function discardLastRun() {
  if (typeof App().DiscardLastRun === "function") App().DiscardLastRun().catch(() => {});
}
// Group last chosen with the run tab's group selector (kept across re-renders
// so the selector and the heading show what is targeted).
let runGroupSel = "";
// （グループ未設定） in the group selector: the devices without a group (a
// deleted group leaves its devices there; they could not be run before).
const RUN_UNGROUPED = "__ungrouped__";
function runGroupName() { return runGroupSel === RUN_UNGROUPED ? "" : runGroupSel; }
function runGroupLabel() { return runGroupSel === RUN_UNGROUPED ? t("（グループ未設定）") : runGroupSel; }
// The run tab's devices: the chosen group's, those with a CLI (a GUI-only
// device has nothing to run).
function runGroupDevices() {
  return runGroupSel ? (INV.devices || []).filter(d => (d.group || "") === runGroupName() && !d.cliOff) : [];
}
// The command set for the next run only: "" = each device's own; a set's
// name = that set on every target; RUN_ADHOC = the commands typed in runAdHoc
// (one per line, 1-second pause). Nothing is saved to the devices.
const RUN_ADHOC = "__adhoc__";
let runSetSel = "", runAdHoc = "";
function runAdHocCommands() {
  return runAdHoc.split(/\r?\n/).map(s => s.trim()).filter(Boolean).map(text => ({ text, pauseSec: 1, serialSec: 1 }));
}
// The set name the run tab shows for a device, and the set object it runs.
function runSetName(d) { return runSetSel === RUN_ADHOC ? t("（今回のみ入力したコマンド）") : (runSetSel || d.commandSet || ""); }
// A device's own set that was deleted (or renamed by hand in a CSV): the
// row says so instead of showing the name as if it still ran.
function runSetMissing(d) {
  return !runSetSel && !!d.commandSet && !(INV.commandSets || []).some(s => s.name === d.commandSet);
}
function runSetOf(d) {
  if (runSetSel === RUN_ADHOC) return { commands: runAdHocCommands() };
  const name = runSetSel || (d && d.commandSet);
  return (INV.commandSets || []).find(s => s.name === name) || null;
}
// The RunWith / CheckDangerousCommands request for names in the chosen group.
function runRequest(names, dryRun) {
  return {
    names, group: runGroupName(), ungrouped: runGroupSel === RUN_UNGROUPED, stage: runStage, dryRun: !!dryRun, direct: runDirect,
    commandSet: runSetSel && runSetSel !== RUN_ADHOC ? runSetSel : "",
    adHoc: runSetSel === RUN_ADHOC ? runAdHocCommands() : [],
  };
}
// 作業タイミング of the next run: "" / before / during / after. It goes into
// the run folder and log file names (…_before.txt) so the logs of one
// maintenance job can be told apart, and the 実行履歴 tab can pair a before
// with an after and show what changed.
let runStage = "";
// 作業タイミング: 今回だけ入力 — the select's value that opens the word
// dialog; the word itself becomes runStage (anything outside STAGES), goes
// into the folder and file names as it is, and is shown as it is. The last
// typed word is kept for 入力を編集.
const RUN_STAGE_CUSTOM = "__custom__";
// While a typed word is in force, the list also offers "…の語を変える…":
// choosing the selected entry again fires no change event, so without it
// the word could only be changed from the 入力を編集 button (v1.9.36).
const RUN_STAGE_EDIT = "__custom_edit__";
let runStageWord = "";
function isCustomStage(st) { return !!st && !STAGES.includes(st); }
// 踏み台を使わずに接続: this run (and the 接続 buttons of the run tab) reach
// every device directly, its jump hosts left out — on site, plugged into
// the devices' network. Nothing is saved.
let runDirect = false;
function devHasBastion(d) { return !!d.useMyBastion || (d.bastions || []).some(b => b.host) || !!(d.bastion && d.bastion.host); }
// The line a run's confirmation adds when it goes without jump hosts — or,
// going through them, when devices ask for My jump host and none is
// registered (each of them would only fail).
function directNote(direct, names) {
  if (direct) return `<br><span style="font-size:12px;color:var(--warn)">${esc(t("踏み台を使わずに、この PC から各機器へ直接接続します"))}</span>`;
  const set = new Set(names || []);
  const n = runGroupDevices().filter(d => set.has(d.name) && d.useMyBastion).length;
  if (n && !(INV.myBastions || []).some(b => b.host)) return `<br><span style="font-size:12px;color:var(--err)">${esc(t("⚠ 「自分の踏み台を先に通る」機器が {n} 台ありますが、自分の踏み台が登録されていません（設定タブ）。この機器は接続できません", { n }))}</span>`;
  return "";
}
const STAGES = ["", "before", "during", "after"];
// Excel-like sort and filter of the run table. Display only: the backend
// runs devices in inventory order. While a filter is active, only the
// VISIBLE checked devices run, so a row the filter hides can never be run
// by mistake (the toolbar says how many hidden rows are checked).
let runSort = { key: "", dir: 1 };
// exact: one device by its exact name (the history tab's 戻す → 実行タブへ
// hands over one device; a text filter "lab-sw1" would also show lab-sw10).
// While set, the table shows that device alone, with a chip to clear it;
// typing in the text filter or changing the group clears it too.
const runFilter = { text: "", site: "", status: "", exact: "" };
function runFilterSetExact(name) { runFilter.exact = name || ""; }
const PHASE_ORDER = { error: 0, canceled: 1, connecting: 2, login: 3, running: 4, saving: 5, queued: 6, done: 7, off: 8 };
function runFilterActive() { return !!(runFilter.text || runFilter.site || runFilter.status || runFilter.exact); }
function runVisible(devs) {
  const q = runFilter.text.trim().toLowerCase();
  let out = devs.filter(d => {
    const st = runState[d.name] || { phase: d.enabled ? "queued" : "off" };
    if (runFilter.exact) return d.name === runFilter.exact;
    if (q && ![d.name, d.host, d.site || "", d.role || "", runSetName(d), profileName(d.osType)].some(v => String(v).toLowerCase().includes(q))) return false;
    if (runFilter.site && (d.site || "") !== runFilter.site) return false;
    if (runFilter.status && !(st.phase === runFilter.status || (runFilter.status === "running" && ["connecting", "login", "saving"].includes(st.phase)))) return false;
    return true;
  });
  if (runSort.key) {
    const val = d => {
      if (runSort.key === "phase") { const st = runState[d.name] || { phase: d.enabled ? "queued" : "off" }; return PHASE_ORDER[st.phase] ?? 9; }
      return String(d[runSort.key] || "").toLowerCase();
    };
    // Natural order: 10.0.0.9 before 10.0.0.10, sw2 before sw10.
    out = out.slice().sort((a, b) => { const x = val(a), y = val(b); return (typeof x === "number" ? (x < y ? -1 : x > y ? 1 : 0) : x.localeCompare(y, undefined, { numeric: true })) * runSort.dir; });
  }
  return out;
}
// Devices the run buttons act on: the checked ones of the group, narrowed to
// the visible rows while a filter is on.
// A device of the run tab's group by name. The run (and its live events) is
// keyed by name, which is unique within a group but not across groups.
function runDev(name) {
  return runGroupDevices().find(x => x.name === name);
}
function runTargetDevices() {
  const devs = runGroupDevices();
  return (runFilterActive() ? runVisible(devs) : devs).filter(d => d.enabled);
}
function stageLabel(st) {
  return ({ "": t("指定なし"), before: t("作業前"), during: t("作業中"), after: t("作業後"), work: t("作業中"), schedule: t("予約") })[st] || st;
}

// Fraction of a device's whole run that is behind it, as a percentage.
// Connect and login get fixed slices up front so the bar moves as soon as work
// starts; the command phase fills the long middle; a device that errored keeps
// the position it reached, which is what says "it died during login".
function runPct(st) {
  const total = st.total || 0;
  const cmdPart = total > 0 ? Math.round((st.done || 0) / total * 70) : 35;
  switch (st.phase) {
    case "connecting": return 10;
    case "login": return 25;
    case "running": return 25 + cmdPart;
    case "saving": return 97;
    case "done": return 100;
    case "error": return Math.max(12, 25 + cmdPart);
    case "canceled": return st.total > 0 ? Math.max(12, 25 + cmdPart) : 0;
    default: return 0; // queued / off
  }
}

function renderRun() {
  const root = document.getElementById("tab-run");
  // A set chosen for this run that has since been renamed or deleted: back to
  // each device's own (the selector could not show it, and the run would fail).
  if (runSetSel && runSetSel !== RUN_ADHOC && !(INV.commandSets || []).some(s => s.name === runSetSel)) runSetSel = "";
  // Targets appear only after a group is chosen (no accidental all-device
  // runs). Every device of the group is listed so 実行対象 can be toggled
  // right here; unchecked ones show as 対象外.
  const devs = runGroupDevices();
  const visible = runVisible(devs);
  const filtered = runFilterActive();
  // Keep the filter box's focus and caret across the re-render.
  const focusId = document.activeElement && document.activeElement.id;
  const focusSel = focusId === "run-filter" ? boxSelection(document.activeElement) : null;
  const rows = visible.map(d => {
    const st = runState[d.name] || { phase: d.enabled ? "queued" : "off" };
    // One continuous bar per device across 接続 → ログイン → コマンド → 保存, so a
    // row shows how far along it is even before the first command is sent (the
    // bar used to appear only once commands started, leaving connect/login blank).
    const pct = runPct(st);
    const tip = st.total > 0
      ? t("{a} / {b} コマンド完了", { a: st.done || 0, b: st.total })
      : statusLabel(st.phase);
    // The number line only means something once a command count is known; the
    // phase itself is already spelled out beside the status dot. During a
    // command's configured 待機 the seconds still to go ride alongside it, so a
    // long pause reads as a countdown instead of a frozen row.
    // Beside the count: how long until *all* of this device's remaining
    // commands are done (not just the current command's pause) — refreshed
    // every second by updateEta via the data-dev hook.
    const eta = devEta(d.name, st);
    const pnum = st.total > 0 ? `<div class="pnum">${st.done || 0}/${st.total}<span class="pwait pdev-eta" data-dev="${esc(d.name)}">${eta ? " " + esc(eta) : ""}</span></div>` : "";
    // Before any run of the row: the values its device gets (変数).
    const fillNote = !runState[d.name] && !running ? fillRowNote(d) : null;
    const pbar = st.phase === "off" ? ""
      : `<div class="pbar" data-tip="${esc(tip)}"><i class="pf-${st.phase}" style="width:${pct}%"></i></div>${pnum}`;
    return `<tr>
      <td><input type="checkbox" data-enable="${esc(d.id)}" ${d.enabled ? "checked" : ""} ${running ? "disabled" : ""}></td>
      <td><span class="dot st-${st.phase === "off" ? "queued" : st.phase}"></span>${statusLabel(st.phase)}${st.warnings && st.warnings.length ? ` <span class="badge" style="color:var(--warn);border:1px solid var(--warn);background:none" data-tip="${esc(st.warnings.map(terr).join(String.fromCharCode(10)))}">${esc(t("警告 {n}", { n: st.warnings.length }))}</span>` : ""}${pbar}</td>
      <td${DEVICE_TINTS[d.termColor] ? ` style="box-shadow:inset 4px 0 0 ${DEVICE_TINTS[d.termColor].band}"` : ""}><div class="clip" data-tip="${esc(d.name)}"><b>${esc(d.name)}</b></div></td>
      <td class="mono"><div class="clip" data-tip="${esc(d.host)}">${esc(d.host)}</div></td>
      <td><div class="clip" data-tip="${esc(d.site || "")}">${esc(d.site || "")}</div></td>
      <td><div class="clip" data-tip="${esc(d.role || "")}">${esc(d.role || "")}</div></td>
      <td class="muted"><div class="clip" data-tip="${esc(runSetMissing(d) ? t("コマンドセット「{s}」は存在しません（削除または改名）。機器の編集で割り当て直してください。このままだとログインのみで終わります", { s: d.commandSet }) : runSetName(d) || t("コマンドセット未割り当て: ログインのみで終わります"))}" ${runSetSel ? 'style="color:var(--accent)"' : (runSetMissing(d) || !runSetName(d) ? 'style="color:var(--warn)"' : "")}>${esc(runSetMissing(d) ? t("{s}（存在しません）", { s: d.commandSet }) : runSetName(d) || t("（なし）"))}</div></td>
      ${fillNote ? `<td class="muted mono"><div class="clip" data-tip="${esc(fillNote.text)}" style="color:${fillNote.warn ? "var(--warn)" : "#7dd3fc"}">${esc(fillNote.text)}</div></td>` : `<td class="muted mono"><div class="${st.phase === "error" || (st.warnings && st.warnings.length) ? "clip2 run-msg" : "clip"}" ${st.phase === "error" || (st.warnings && st.warnings.length) ? `data-msg="${esc(d.name)}" data-tip="${esc(t("クリックで全文を表示"))}"` : `data-tip="${esc(runMsg(st))}"`}>${esc(runMsgShort(st))}</div></td>`}
      <td style="text-align:right;white-space:nowrap">
        ${st.output ? `<span class="link" data-output="${esc(d.name)}" data-tip="${esc(t("接続確認で機器が表示した内容を見ます（ログは残していません）"))}">${esc(t("出力"))}</span> ` : ""}
        ${st.logPath ? `<span class="link" data-watch="${esc(st.logPath)}" data-tip="${esc(t("機器の画面を表示のみで開きます（実行中は出力をそのまま追います）"))}">${esc(t("画面"))}</span> <span class="link" data-log="${esc(st.logPath)}">${esc(t("ログ表示"))}</span> ` : ""}
        ${!running && /ホストキーが前回接続時と異なります/.test(st.message || "") ? (hopKeyMismatch(st.message)
          ? `<button class="btn sm warn-outline" data-hopkey="${esc(d.id)}" data-tip="${esc(t("踏み台のホストキーが変わっています。踏み台を交換したときだけ、記録した鍵を忘れて再実行します（機器の鍵は変わりません）"))}">${esc(t("踏み台のホストキーを忘れる…"))}</button> `
          : `<button class="btn sm warn-outline" data-hk="${esc(d.id)}">${esc(t("鍵を許可して再実行"))}</button> `) : ""}
        ${running && ["queued", "connecting", "login", "running", "saving"].includes(st.phase) && !cancelling
          ? `<button class="btn sm err-outline" data-stop="${esc(d.name)}" ${st.stopping ? "disabled" : ""} data-tip="${esc(t("この機器だけ止めます（ほかの機器は続けます）"))}">${esc(st.stopping ? t("中止中…") : t("止める"))}</button> ` : ""}
        ${!running ? `<button class="btn sm act-edit" data-editdev="${esc(d.id)}" data-tip="${esc(t("この機器の設定（アドレス・認証情報・踏み台など）を開きます。失敗の原因をここで直して ↻ で再実行"))}">${esc(t("編集"))}</button> ` : ""}
        ${!running && st.phase === "error" && expectTimeoutMsg(st.message) ? `<button class="btn sm" data-editprof="${esc(d.id)}" data-tip="${esc(t("応答待ちのタイムアウトは OS タイプ（プロンプト・ページャ解除・確認への自動応答）で直します。この機器の OS タイプ「{p}」を開きます", { p: profileNameOf(d.osType) }))}">${esc(t("OS タイプ…"))}</button> ` : ""}
        ${!running ? `<button class="btn sm" data-dry1="${esc(d.id)}" data-tip="${esc(t("この 1 台だけ接続とログインを確認します（コマンドは送らず、ログも残しません）。実行対象のチェックは変わりません"))}">⚡</button> ` : ""}
        <button class="btn sm act-conn" data-term="${esc(d.id)}" data-tip="${esc(CONNECT_TIP)}">${esc(t("接続"))}</button>
      </td>
    </tr>`;
  }).join("");

  const enabledCount = (filtered ? visible : devs).filter(d => d.enabled).length;
  // 並べて接続 opens the ticked devices that have a CLI (GUI-only ones have
  // no terminal): the count on its button.
  const tileOrder = new Map(visible.map((d, i) => [d.id, i]));
  const tileDevs = runTargetDevices().filter(d => !d.cliOff).sort((a, b) => (tileOrder.get(a.id) ?? 1e9) - (tileOrder.get(b.id) ?? 1e9));
  const tileCount = tileDevs.length;
  const hiddenChecked = filtered ? devs.filter(d => d.enabled && !visible.includes(d)).length : 0;
  const sites = [...new Set(devs.map(d => d.site || "").filter(Boolean))].sort();
  const sortArrow = k => runSort.key === k ? (runSort.dir > 0 ? " ▲" : " ▼") : "";
  const th = (k, label, w) => `<th ${w ? `style="width:${w}"` : ""} class="sortable" tabindex="0" data-sort="${k}" data-tip="${esc(t("クリックで並び替え"))}">${esc(label)}${sortArrow(k)}</th>`;
  const vals = Object.values(runState);
  const failedCount = vals.filter(s => s.phase === "error").length;
  // ↻ counts the rows it would re-run (unfinishedNames).
  const unfinished = unfinishedNames().map(n => runState[n]);
  // A row whose ⚡ passed but whose batch commands never ran counts with
  // the failures (realPending).
  const retryFailed = unfinished.filter(s => s.phase === "error" || s.phase === "done").length;
  const retryCanceled = unfinished.filter(s => s.phase === "canceled").length;
  const retryLabel = retryFailed && retryCanceled ? t("↻ 失敗・中止のみ再実行（{n}台）", { n: retryFailed + retryCanceled })
    : retryCanceled ? t("↻ 中止分のみ再実行（{n}台）", { n: retryCanceled })
    : t("↻ 失敗のみ再実行（{n}台）", { n: retryFailed });
  const hasResults = vals.length > 0;
  const groups = INV.deviceGroups || [];
  const ungroupedCount = (INV.devices || []).filter(d => !d.group).length;
  // The jump-host choice shows only for a group that has jump hosts (and is
  // off for one that has none, so it is never on unseen).
  const anyBastion = devs.some(devHasBastion);
  if (!anyBastion) runDirect = false;
  // Fewer than half the group checked: the heading says so in the warning
  // colour (a single device left ticked after a test is easy to miss).
  const fewChecked = runGroupSel && devs.length > 0 && enabledCount < (filtered ? visible.length : devs.length) / 2;
  const html = `
    <div class="page-head">
      <div><div class="page-title">${esc(t("実行"))}${runGroupSel ? ` <span style="font-size:15px;font-weight:600;color:var(--accent)">${esc(runGroupSel === RUN_UNGROUPED ? runGroupLabel() : t("グループ「{g}」", { g: runGroupSel }))}</span>` : ""}</div>
        <div class="page-sub"${fewChecked ? ' style="color:var(--warn)"' : ""}>${esc(runGroupSel ? (filtered ? t("絞り込み中: 表示 {b} 台のうち対象 {a} 台（表示されている機器だけが実行されます）", { a: enabledCount, b: visible.length }) : t("対象 {a} / {b} 台", { a: enabledCount, b: devs.length })) : t("まず「グループで対象を選択…」から実行するグループを選んでください"))}${runGroupSel && !filtered ? hintI(t("チェック＝実行対象。Shift+クリックで範囲をまとめて切替")) : ""}${runGroupSel ? " " + gridDraftBadge(runGroupSel, true) : ""}</div></div>
      <div class="row-inline" style="gap:10px;align-items:center;flex-wrap:wrap;justify-content:flex-end">
        <div class="run-stat" style="margin-left:0">
          <div>${esc(t("成功"))} <b id="rc-ok" style="color:var(--ok)">0</b></div>
          <div>${esc(t("失敗"))} <b id="rc-err" style="color:var(--err)">0</b></div>
          <div>${esc(t("実行中"))} <b id="rc-run">0</b></div>
          <div><span data-tip="${esc(t("完了済みコマンド数と経過時間から算出した全体の予想残り時間。実行が進むほど精度が上がります"))}">${esc(t("予想残り"))}</span> <b id="rc-eta">${running ? computeEta() : "—"}</b></div>
        </div>
        ${!running && lastRunDir ? `<button class="btn" id="btn-rundir" data-tip="${esc(t("直前の一括実行のログが入ったフォルダを開きます: {d}", { d: lastRunDir }))}">${esc(t("📂 この実行のフォルダ"))}</button>` : ""}
        ${!running && lastRunDir ? `<button class="btn" id="btn-grep" data-tip="${esc(t("この実行のログファイルすべてを、指定した文字でまとめて検索します（別窓。範囲をログフォルダ全体にもできます）"))}">${esc(t("🔍 ログを grep"))}</button>` : ""}
        ${!running && lastRunAfter ? `<button class="btn" id="btn-cmp-before" data-tip="${esc(t("実行履歴・比較タブへ移り、この作業後の実行（B）を、同じグループの直前の作業前の実行（A）と比較します"))}">${esc(t("⇄ 作業前と比較"))}</button>` : ""}
        <button class="btn" id="btn-logdir">${esc(t("ログフォルダを開く"))}</button>
      </div>
    </div>
    <div class="run-toolbar">
      <button class="btn run" id="btn-run" ${running || (enabledCount === 0 && !runFilter.exact) ? "disabled" : ""}>${esc(filtered ? t("▶ 表示中の {n} 台を実行", { n: enabledCount }) : t("▶ 一括実行"))}</button>
      <button class="btn" id="btn-dry" ${running || (enabledCount === 0 && !runFilter.exact) ? "disabled" : ""} data-tip="${esc(t("接続とログインだけを行い、コマンドは送りません。ログも残しません。認証情報や到達性の事前確認に"))}">${esc(t("⚡ 接続確認のみ"))}</button>
      <button class="btn danger" id="btn-cancel" ${running && !cancelling ? "" : "disabled"}>${esc(cancelling ? t("中止中…") : t("■ 中止"))}</button>
      ${!running && (retryFailed || retryCanceled) ? `<button class="btn err-outline" id="btn-retry">${esc(retryLabel)}</button>` : ""}
      ${!running && failedCount ? `<button class="btn" id="btn-fail-csv" data-tip="${esc(t("エラーになった機器を、機器名・IP・拠点・接続方式・踏み台・エラー内容の表（CSV）にして export\\run-results に書き出します。パスワードは含みません"))}">${esc(t("⇩ エラーの機器をCSV出力（{n}台）", { n: failedCount }))}</button>` : ""}
      ${runGroupSel && devs.length ? `<button class="btn" id="btn-tile" ${tileCount === 0 ? "disabled" : ""} data-tip="${esc(t("チェックした実行対象の機器（絞り込み中は表示中の機器だけ）の端末窓をまとめて開き、画面いっぱいに並べます（最大 16 台）。各窓の「同時入力」をオンにすると、どれか 1 つの窓で打ったキーがオンの窓すべてに送られます（最初からオンで開くかは設定タブで選べます）。「踏み台: 使わない」もこの窓に効きます"))}">${esc(t("並べて接続（{n}台）", { n: tileCount }))}</button>` : ""}
      ${!running && hasResults ? `<button class="btn" id="btn-clear" data-tip="${esc(t("表の結果を消して全機器を「順番待ち」に戻します（ログは残ります）"))}">${esc(t("✕ 結果をクリア"))}</button>` : ""}
      <div style="flex-basis:100%;height:0;margin:-4px 0 0"></div>
      ${groups.length || ungroupedCount ? `<select id="run-grp" class="btn" style="padding-right:8px" ${running ? "disabled" : ""}>
        <option value="">${esc(t("グループで対象を選択…"))}</option>
        ${groups.map(g => `<option value="${esc(g.name)}" ${g.name === runGroupSel ? "selected" : ""}>${esc(t("{g}（{n}台）", { g: g.name, n: groupCount(g.name) }))}</option>`).join("")}
        ${ungroupedCount ? `<option value="${RUN_UNGROUPED}" ${runGroupSel === RUN_UNGROUPED ? "selected" : ""}>${esc(t("{g}（{n}台）", { g: t("（グループ未設定）"), n: ungroupedCount }))}</option>` : ""}
      </select>
      <button class="btn" id="run-grp-find" ${running ? "disabled" : ""} data-tip="${esc(t("グループ名・機器名・IP・拠点で探して選びます。最近使ったグループが上に出ます（Ctrl+G）"))}">${esc(t("🔍 探す"))}</button>` : ""}
      <select id="run-stage" class="btn" style="padding-right:8px" ${running ? "disabled" : ""} data-tip="${esc(t("作業前／作業中／作業後のどのタイミングの取得かを選びます。ログのフォルダ名とファイル名に付き、実行履歴・比較タブで作業前と作業後を比較できます。「今回だけ入力…」で、その場で決めた語（切替前・rollback など）を付けられます。選んだ値は実行が終わっても変わりません"))}">
        ${STAGES.map(st => `<option value="${st}" ${st === runStage ? "selected" : ""}>${esc(st ? t("作業タイミング: {s}", { s: stageLabel(st) }) : t("作業タイミング: 指定なし"))}</option>`).join("")}
        <option value="${RUN_STAGE_CUSTOM}" ${isCustomStage(runStage) ? "selected" : ""}>${esc(isCustomStage(runStage) ? t("作業タイミング: 今回だけ入力（{s}）", { s: runStage }) : t("作業タイミング: 今回だけ入力…"))}</option>
        ${isCustomStage(runStage) ? `<option value="${RUN_STAGE_EDIT}">${esc(t("作業タイミング: 今回だけ入力の語を変える…"))}</option>` : ""}
      </select>
      ${isCustomStage(runStage) && !running ? `<button class="btn sm" id="run-stage-edit">${esc(t("入力を編集…"))}</button>` : ""}
      ${runGroupSel && !running && typeof App().CutWorkCycle === "function" ? `<button class="btn" id="btn-cut-work" data-tip="${esc(t("次の対話接続から新しい作業中フォルダに記録します"))}">${esc(t("作業中を区切る"))}</button>` : ""}
      ${anyBastion ? `<select id="run-route" class="btn${runDirect ? " warn-outline" : ""}" style="padding-right:8px" ${running ? "disabled" : ""} data-tip="${esc(t("この実行と、この表の「接続」だけ、踏み台を通らずにこの PC から機器へ直接接続します（現場で機器のネットワークにつないでいるときなど）。機器の設定は変わりません"))}">
        <option value="" ${runDirect ? "" : "selected"}>${esc(t("踏み台: 機器の設定どおり"))}</option>
        <option value="direct" ${runDirect ? "selected" : ""}>${esc(t("踏み台: 使わない（直接接続）"))}</option>
      </select>` : ""}
      <select id="run-set" class="btn" style="padding-right:8px;max-width:260px" ${running ? "disabled" : ""} data-tip="${esc(t("この実行だけ、全機器で使うコマンドセットを差し替えます（機器の割り当ては変わりません）。「今回だけ入力…」で、その場で打ったコマンドを流せます"))}">
        <option value="" ${!runSetSel ? "selected" : ""}>${esc(t("コマンド: 機器ごとの設定どおり"))}</option>
        ${(INV.commandSets || []).map(cs => `<option value="${esc(cs.name)}" ${cs.name === runSetSel ? "selected" : ""}>${esc(t("コマンド: {s}（今回のみ）", { s: cs.name }))}</option>`).join("")}
        <option value="${RUN_ADHOC}" ${runSetSel === RUN_ADHOC ? "selected" : ""}>${esc(runSetSel === RUN_ADHOC ? t("コマンド: 今回だけ入力（{n} 行）", { n: runAdHocCommands().length }) : t("コマンド: 今回だけ入力…"))}</option>
      </select>
      ${runSetSel === RUN_ADHOC && !running ? `<button class="btn sm" id="run-adhoc-edit">${esc(t("入力を編集…"))}</button>` : ""}
    </div>
    ${runLidNote()}
    ${runGroupSel && devs.length ? `<div class="run-toolbar" style="margin-top:-8px;gap:8px">
      <input id="run-filter" class="btn" style="width:280px;text-align:left;cursor:text" placeholder="${esc(t("絞り込み（機器名・IP・拠点・役割・OS・コマンドセット）"))}" value="${esc(runFilter.text)}">
      <select id="run-filter-site" class="btn" style="padding-right:8px"><option value="">${esc(t("拠点: すべて"))}</option>${sites.map(s => `<option value="${esc(s)}" ${s === runFilter.site ? "selected" : ""}>${esc(s)}</option>`).join("")}</select>
      <select id="run-filter-status" class="btn" style="padding-right:8px"><option value="">${esc(t("状態: すべて"))}</option>${["queued", "off", "done", "error", "canceled", "running"].map(p => `<option value="${p}" ${p === runFilter.status ? "selected" : ""}>${esc(statusLabel(p))}</option>`).join("")}</select>
      ${runFilter.exact ? `<span class="chip sel" id="run-exact" style="cursor:pointer" data-tip="${esc(t("この機器だけを表示しています。クリックで解除"))}">${esc(t("この機器だけ: {n} ✕", { n: runFilter.exact }))}</span>` : ""}
      ${filtered ? `<button class="btn sm" id="run-filter-clear">${esc(t("✕ 絞り込み解除"))}</button>` : ""}
      ${runSort.key ? `<button class="btn sm" id="run-sort-clear">${esc(t("並び順を戻す"))}</button>` : ""}
      ${hiddenChecked ? `<span class="warn-box inline">${esc(t("⚠ 非表示の行にチェック済みが {n} 台あります。この実行には含まれません（含めるには絞り込みを解除）", { n: hiddenChecked }))}</span>` : ""}
    </div>` : ""}
    <div class="panel scrollx">
      ${devs.length === 0 ? `<div class="empty">${esc(runGroupSel ? t("このグループには機器がありません。機器一覧で追加してください。") : t("「グループで対象を選択…」から実行するグループを選んでください。"))}</div>`
        : visible.length === 0 ? `<div class="empty">${esc(t("絞り込みに一致する機器がありません"))}</div>`
        : `<table class="fixed" data-colw="run"><thead><tr>
           <th style="width:36px"><input type="checkbox" id="run-chk-all" ${visible.length && visible.every(d => d.enabled) ? "checked" : ""} ${running ? "disabled" : ""} data-tip="${esc(filtered ? t("表示中の行を全選択/全解除") : t("全選択/全解除"))}"></th>
           ${th("phase", t("状態"), "126px")}${th("name", t("機器名"), "132px")}${th("host", t("IPアドレス"), "112px")}
           ${th("site", t("拠点名"), "84px")}${th("role", t("役割"), "84px")}${th("commandSet", t("コマンドセット"), "126px")}
           <th>${esc(t("メッセージ"))}</th><th style="width:${LANG === "ja" ? 220 : 240}px"></th></tr></thead><tbody id="run-body">${rows}</tbody></table>`}
    </div>`;
  // The table panel scrolls inside itself and a run redraws the tab on every
  // device event: the panel stays (only its contents swapped) so the scroll
  // offset — and a scrollbar drag in progress — survive, and so does the
  // filter box being typed in (see renderListTab). A different group /
  // filter / sort starts from the top.
  renderListTab(root, html, [runGroupSel, runFilter, runSort], "run-filter");

  // Filter / sort wiring. The text box re-renders on every keystroke; a box
  // kept across the redraw is wired already and keeps its caret.
  const fIn = document.getElementById("run-filter");
  if (fIn && !fIn._lvWired) {
    fIn._lvWired = true;
    // Typing a filter ends the one-device view (exact): the text is the filter now.
    wireFilterInput(fIn, () => { runFilter.text = fIn.value; runFilter.exact = ""; renderRun(); }, val => { runFilter.text = val; runFilter.exact = ""; });
  }
  if (fIn && focusId === "run-filter" && document.activeElement !== fIn) { fIn.focus(); restoreBoxSelection(fIn, focusSel); }
  const fExact = document.getElementById("run-exact");
  if (fExact) fExact.onclick = () => { runFilter.exact = ""; renderRun(); };
  const fSite = document.getElementById("run-filter-site");
  if (fSite) fSite.onchange = () => { runFilter.site = fSite.value; renderRun(); };
  const fSt = document.getElementById("run-filter-status");
  if (fSt) fSt.onchange = () => { runFilter.status = fSt.value; renderRun(); };
  const fClr = document.getElementById("run-filter-clear");
  if (fClr) fClr.onclick = () => { runFilter.text = runFilter.site = runFilter.status = runFilter.exact = ""; renderRun(); };
  const sClr = document.getElementById("run-sort-clear");
  if (sClr) sClr.onclick = () => { runSort = { key: "", dir: 1 }; renderRun(); };
  root.querySelectorAll("th.sortable").forEach(el => {
    el.onclick = () => {
      const k = el.dataset.sort;
      runSort = runSort.key === k ? { key: k, dir: -runSort.dir } : { key: k, dir: 1 };
      renderRun();
    };
    wireSortKeys(el);
  });
  wireColResize(root);
  root.querySelectorAll("[data-hk]").forEach(b => b.onclick = async () => {
    const dev = devById(b.dataset.hk);
    if (!dev) return;
    const n = dev.name;
    // The row is another device's (runRowOther): this device's key stays.
    if (runRowOtherStop(n)) return;
    // A row a ⚡ left is checked again, not run for real (review
    // 2026-12-04 S-1): the button says which.
    const p = rerunPlan([n]);
    const ok = await uiConfirm({
      title: t("ホストキーが前回と異なります"),
      message: t("機器「<b>{n}</b>」のホストキーが前回接続時と変わっています。<br><b>機器を交換した／OSを再インストールした</b>場合だけ許可してください。心当たりがなければ、なりすましの可能性があるため許可せずネットワーク管理者に確認してください。", { n: esc(n) }),
      okLabel: p.check.length || (p.batch.length && lastRunDry) ? t("機器を交換したので許可して接続確認") : t("機器を交換したので許可して再実行"),
      danger: true,
    });
    if (!ok) return;
    if (p.batch.length && (await confirmRerun(p.batch, "", p.own)) === false) return;
    try { await App().ClearHostKeys(dev.id); rerunOneAfterKey(n); }
    catch (e) { toast(terr(e), "err"); }
  });
  // A jump host's key changed: its pin is shared by every device behind it,
  // so the device's own 許可 would not help (and ClearHostKeys never touched
  // it). Forget the hop's pin after a confirmation, then re-run this device.
  root.querySelectorAll("[data-hopkey]").forEach(b => b.onclick = async () => {
    const dev = devById(b.dataset.hopkey);
    if (!dev || runRowOtherStop(dev.name)) return;
    const st = runState[dev.name] || {};
    if (!(await forgetHopKeys(dev, st.message || ""))) return;
    // A ⚡ row is checked again, a batch row repeats the batch (review
    // 2026-12-04 S-1).
    const p = rerunPlan([dev.name]);
    if (p.batch.length && (await confirmRerun(p.batch, "", p.own)) === false) return;
    rerunOneAfterKey(dev.name);
  });
  // ⚡ on a row: a dry run of this one device, the checkboxes untouched (a
  // test of one device used to mean 全解除 → tick one → ⚡ → forget to
  // tick the rest back). The other rows stay as they are.
  root.querySelectorAll("[data-dry1]").forEach(b => b.onclick = async () => {
    const dev = devById(b.dataset.dry1);
    if (!dev || running) return;
    const keepDry = lastRunDry, keepReq = lastRunReq;
    toast(t("「{n}」1 台だけ接続確認を始めました", { n: dev.name }), "ok");
    // Built from the toolbar as shown (not partial: lastRunReq may be
    // another group's); keepRows leaves the other rows' results in place.
    await doRun([dev.name], true, false, true, null, true);
    // A later ↻ belongs to the batch before this check, not to the check.
    lastRunDry = keepDry; lastRunReq = keepReq;
  });

  document.getElementById("btn-run").onclick = () => startRun(false);
  // 並べて接続: the same devices a run would take (the ticked ones, only the
  // visible ones while filtered), in the table's order.
  const btnTile = document.getElementById("btn-tile");
  if (btnTile) btnTile.onclick = () => tiledConnect(tileDevs.map(d => d.id), runDirect);
  document.getElementById("btn-dry").onclick = () => startRun(true);
  const setSel = document.getElementById("run-set");
  if (setSel) setSel.onchange = async () => {
    if (setSel.value === RUN_ADHOC && !(await adHocDialog())) { setSel.value = runSetSel; return; }
    runSetSel = setSel.value;
    renderRun();
  };
  const adEdit = document.getElementById("run-adhoc-edit");
  if (adEdit) adEdit.onclick = async () => { if (await adHocDialog()) renderRun(); };
  const stageSel = document.getElementById("run-stage");
  if (stageSel) stageSel.onchange = async () => {
    if (stageSel.value === RUN_STAGE_CUSTOM || stageSel.value === RUN_STAGE_EDIT) {
      if (!(await stageWordDialog())) { stageSel.value = isCustomStage(runStage) ? RUN_STAGE_CUSTOM : runStage; return; }
    } else runStage = stageSel.value;
    renderRun();
  };
  const stEdit = document.getElementById("run-stage-edit");
  if (stEdit) stEdit.onclick = async () => { if (await stageWordDialog()) renderRun(); };
  const routeSel = document.getElementById("run-route");
  if (routeSel) routeSel.onchange = () => { runDirect = routeSel.value === "direct"; renderRun(); };
  document.getElementById("btn-cancel").onclick = async () => {
    // Stopping is immediate for queued devices; a device in the middle of a
    // command stops as soon as that command's read returns. The confirm
    // prevents a stray click from killing a long batch.
    const inFlight = Object.values(runState).filter(s => ["connecting", "login", "running", "saving"].includes(s.phase)).length;
    const queued = Object.values(runState).filter(s => s.phase === "queued").length;
    const ok = await uiConfirm({
      title: t("一括実行を中止"),
      message: t("実行中 <b>{a} 台</b>を打ち切り、未実行 <b>{b} 台</b>は開始しません。<br>完了済みの機器のログはそのまま残ります。中止しますか？", { a: inFlight, b: queued }),
      okLabel: t("■ 中止する"),
      danger: true,
    });
    if (!ok || !running) return;
    cancelling = true;
    renderRun();
    // A cancel the backend could not take (an internal error) must not leave
    // the button on 中止中… until the batch ends on its own.
    try { await App().CancelRun(); }
    catch (e) { cancelling = false; renderRun(); toast(t("中止できませんでした") + ": " + terr(e), "err"); }
  };
  const btnRetry = document.getElementById("btn-retry");
  if (btnRetry) btnRetry.onclick = retryUnfinished;
  const btnFailCsv = document.getElementById("btn-fail-csv");
  if (btnFailCsv) btnFailCsv.onclick = exportRunFailures;
  const btnClear = document.getElementById("btn-clear");
  // The 📂 button belongs to the results: it goes with them.
  // Failed / canceled devices and their ↻ re-run go with it: asked first,
  // as the group switch does (review 2026-11-23).
  if (btnClear) btnClear.onclick = async () => {
    const failed = unfinishedNames().length;
    if (failed && !await uiConfirm({
      title: t("実行結果のクリア"),
      message: t("前回の実行結果と再実行ボタン（失敗・中止 {n}台）は消えます。<br>クリアしますか？", { n: failed }),
      okLabel: t("クリアする"),
      danger: true,
    })) return;
    for (const k in runState) delete runState[k]; lastRunDir = ""; lastRunAfter = null; discardLastRun(); renderRun();
  };
  document.getElementById("btn-logdir").onclick = () => App().OpenLogDir().catch(e => toast(terr(e), "err"));
  const btnRunDir = document.getElementById("btn-rundir");
  if (btnRunDir) btnRunDir.onclick = () => App().OpenRunFolder(lastRunDir).catch(e => toast(terr(e), "err"));
  // 🔍 ログを grep: every log of this run searched for a text at once, in
  // the grep window (a status taken from many devices, then "which of
  // them show X" — and which do not).
  const btnGrep = document.getElementById("btn-grep");
  if (btnGrep) btnGrep.onclick = () => App().OpenGrepWindow(lastRunDir).catch(e => toast(terr(e), "err"));
  // 作業中を区切る: the group's interactive sessions share one 作業中 folder
  // (joined while the last session is within 作業中をまとめる時間); this
  // closes it, so the next session starts a new folder. The tooltip says
  // which folder the next session would otherwise join (WorkCycleInfo).
  const btnCut = document.getElementById("btn-cut-work");
  if (btnCut) {
    wireCutWorkTip(btnCut);
    btnCut.onclick = async () => {
      try {
        await App().CutWorkCycle(runGroupName());
        toast(t("作業中を区切りました。次の対話接続から新しいフォルダに記録します"), "ok");
        wireCutWorkTip(btnCut);
      } catch (e) { toast(t("区切れません") + ": " + terr(e), "err"); }
    };
  }
  // 編集 on a row: a failed login is fixed where it failed, and ↻ re-runs it.
  root.querySelectorAll("[data-editdev]").forEach(b => b.onclick = () => { const d = devById(b.dataset.editdev); if (d) editDevice(d); });
  // OS タイプ… on a row: a pager or prompt timeout is fixed in the OS type.
  root.querySelectorAll("[data-editprof]").forEach(b => b.onclick = () => { const d = devById(b.dataset.editprof); if (d) editDeviceProfile(d); });
  // ⇄ 作業前と比較: the history tab, A / B chosen and compared at once.
  const btnCmp = document.getElementById("btn-cmp-before");
  if (btnCmp) btnCmp.onclick = async () => {
    const want = lastRunAfter;
    if (!want) return;
    await switchTab("history");
    if (typeof compareAfterRun === "function") compareAfterRun(want.dir, want.group);
  };
  wireGridBadges(root);
  const runGrp = document.getElementById("run-grp");
  if (runGrp) runGrp.onchange = async () => {
    if (!(await runSwitchGroup(runGrp.value))) runGrp.value = runGroupSel;
  };
  const runFind = document.getElementById("run-grp-find");
  if (runFind) runFind.onclick = runGroupFinder;
  // 実行対象 toggles (Shift+クリック=範囲一括、ヘッダ=全選択/全解除)。
  // Optimistic: the UI flips instantly, the vault write happens behind it.
  const applyEnable = async (ids, on) => {
    if (!ids.length) return; // nothing shown: nothing to flip (and no write)
    const set = new Set(ids);
    (INV.devices || []).forEach(d => { if (set.has(d.id)) d.enabled = on; });
    renderRun();
    try { await App().SetAllDevicesEnabled(on, ids); }
    catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); await refreshInventory(); }
  };
  const runChkAll = document.getElementById("run-chk-all");
  if (runChkAll) runChkAll.onclick = () => applyEnable(visible.map(d => d.id), runChkAll.checked);
  wireShiftRange("run:" + runGroupSel, [...root.querySelectorAll("[data-enable]")], applyEnable);
  root.querySelectorAll("[data-log]").forEach(el => el.onclick = () => showLog(el.dataset.log));
  root.querySelectorAll("[data-output]").forEach(el => el.onclick = () => showRunOutput(el.dataset.output));
  root.querySelectorAll("[data-msg]").forEach(el => el.onclick = () => showRunMessage(el.dataset.msg));
  root.querySelectorAll("[data-stop]").forEach(el => el.onclick = () => stopDevice(el.dataset.stop));
  root.querySelectorAll("[data-watch]").forEach(el => el.onclick = () => App().OpenWatchWindow(el.dataset.watch).catch(e => toast(t("画面を開けません") + ": " + terr(e), "err")));
  wireConnectButtons(root, () => runDirect);
  updateCounts();
}

// The run tab moves to group sel (the selector, and OS タイプ's 保存して接続
// 確認へ). Results (and the 失敗のみ再実行 button) belong to the previous
// group's run — asked about before they go; false when the user keeps them
// (the group stays). The caller redraws when render is false.
async function runSwitchGroup(sel, render = true) {
  const failed = unfinishedNames().length;
  if (failed) {
    const ok = await uiConfirm({
      title: t("実行結果のクリア"),
      message: t("グループを切り替えると、前回の実行結果と再実行ボタン（失敗・中止 {n}台）は消えます。<br>切り替えますか？", { n: failed }),
      okLabel: t("切り替える"),
      danger: true,
    });
    if (!ok) return false;
  }
  for (const k in runState) delete runState[k];
  lastRunDir = ""; // the 📂 folder was the previous group's run
  lastRunAfter = null; // and so was the 作業後 run of ⇄ 作業前と比較
  // And the batch ↻ repeats: a ⚡ failing here then sent the previous
  // group's commands to this group's devices of the same name (review
  // 2026-12-04 S-2). The selector is off while a batch runs.
  if (!running) { lastRunReq = null; lastRunDry = false; }
  runFilter.exact = ""; // the one-device view named a device of the previous group
  discardLastRun(); // an unlock would put the previous group's results back
  // Each device keeps its own チェック state — switching groups no longer
  // rewrites Enabled flags, so selections survive group changes.
  runGroupSel = sel;
  runRecentAdd(sel);
  // 踏み台を使わない is for the group it was chosen for: another group
  // starts from its devices' own settings again — said, since on site
  // the choice has to be made again for every group.
  const wasDirect = runDirect;
  runDirect = false;
  if (render) renderRun(); // the heading names the group: no toast on top
  if (wasDirect && runGroupSel) toast(t("踏み台の選択を「機器の設定どおり」に戻しました（グループごとに選び直してください）"), "warn");
  return true;
}

// ---- 🔍 探す: find the run tab's group by its name or by a device in it ----
// Many groups make the select long; this dialog filters them by group name,
// device name, IP or 拠点 (width-blind, like the list filters) and lists the
// groups used last first. The select stays as it was beside it.
// Kept in memory only (review 2026-12-04 B): a group name is a customer or
// site name, and no group name goes into Web storage (WebView2 writes it to
// disk unencrypted — see saveUIState in app.js). The app's memory keeps it
// across a lock or a language switch (run_recent.go); it starts empty after
// a restart. The copy older builds kept in localStorage is removed.
const RUN_RECENT_KEY = "palaterm_run_recent_groups";
try { localStorage.removeItem(RUN_RECENT_KEY); } catch (e) { /* nothing to remove */ }
let runRecentMem = [];
function runRecent() { return runRecentMem.slice(); }
function runRecentAdd(sel) {
  if (!sel) return;
  runRecentMem = [sel, ...runRecentMem.filter(x => x !== sel)].slice(0, 5);
  // The app keeps it across the reloads of a lock / language switch
  // (run_recent.go); an older backend without it keeps the page's copy only.
  if (typeof App().SetRunRecent === "function") App().SetRunRecent(runRecentMem).catch(() => {});
}
// Read back after an unlock (or a language switch) from the app's memory.
async function runRecentLoad() {
  if (typeof App().GetRunRecent !== "function") return;
  const a = await App().GetRunRecent().catch(() => null);
  if (Array.isArray(a)) runRecentMem = a.filter(x => typeof x === "string").slice(0, 5);
}
// Rows for query q: each group with its device count and, when the group
// itself did not match, the devices that did.
function runFinderRows(q) {
  const fold = s => nfkc(s).toLowerCase();
  const devs = INV.devices || [];
  const all = (INV.deviceGroups || []).map(g => ({ value: g.name, label: g.name }));
  if (devs.some(d => !d.group)) all.push({ value: RUN_UNGROUPED, label: t("（グループ未設定）") });
  const byGroup = new Map(all.map(r => [r.value, []]));
  devs.forEach(d => { const k = d.group || RUN_UNGROUPED; if (byGroup.has(k)) byGroup.get(k).push(d); });
  const rows = all.map(r => ({ ...r, n: byGroup.get(r.value).length, hits: [] }));
  if (!q) {
    const rec = runRecent().filter(v => byGroup.has(v));
    const recSet = new Set(rec);
    return { recent: rec.map(v => rows.find(r => r.value === v)), rest: rows.filter(r => !recSet.has(r.value)) };
  }
  const out = [];
  for (const r of rows) {
    if (fold(r.label).includes(q)) { out.push(r); continue; }
    const hits = byGroup.get(r.value).filter(d => [d.name, d.host, d.site].some(s => s && fold(s).includes(q)));
    if (hits.length) out.push({ ...r, hits });
  }
  // Groups matched by name first, then those found through a device.
  return { recent: [], rest: [...out.filter(r => !r.hits.length), ...out.filter(r => r.hits.length)] };
}
function runGroupFinder() {
  if (running) return;
  const node = h(`<div>
    <h3>${esc(t("実行するグループを探す"))}</h3>
    <div class="field"><input id="rgf-q" placeholder="${esc(t("グループ名・機器名・IP・拠点で絞り込み"))}" autocomplete="off" autofocus></div>
    <div id="rgf-list" class="rgf-list" role="listbox"></div>
    <div class="modal-actions"><button class="btn" id="rgf-cancel">${esc(t("キャンセル"))}</button></div>
  </div>`);
  openModal(node, "mid");
  const qEl = node.querySelector("#rgf-q"), list = node.querySelector("#rgf-list");
  let items = [], cur = 0;
  const row = (r, i) => `<div class="rgf-row${i === cur ? " cur" : ""}" role="option" data-i="${i}" data-val="${esc(r.value)}">
      <span class="rgf-name clip">${esc(r.label)}</span>
      ${r.value === runGroupSel ? `<span class="rgf-now">${esc(t("選択中"))}</span>` : ""}
      <span class="rgf-n">${esc(t("{n} 台", { n: r.n }))}</span>
      ${r.hits.length ? `<div class="rgf-hit clip">${esc(t("一致した機器: {s}", { s: r.hits.slice(0, 3).map(d => d.name + (d.host ? ` (${d.host})` : "")).join("、") + (r.hits.length > 3 ? t(" ほか {n} 台", { n: r.hits.length - 3 }) : "") }))}</div>` : ""}
    </div>`;
  const draw = () => {
    const q = nfkc(qEl.value.trim()).toLowerCase();
    const { recent, rest } = runFinderRows(q);
    items = [...recent, ...rest];
    if (cur >= items.length) cur = Math.max(0, items.length - 1);
    let i = 0;
    const part = (head, rs) => rs.length ? (head ? `<div class="rgf-head">${esc(head)}</div>` : "") + rs.map(r => row(r, i++)).join("") : "";
    list.innerHTML = !items.length ? `<div class="empty">${esc(t("一致するグループがありません"))}</div>`
      : q ? part("", rest)
      : part(t("最近使ったグループ"), recent) + part(recent.length ? t("すべてのグループ") : "", rest);
    const c = list.querySelector(".rgf-row.cur");
    if (c) c.scrollIntoView({ block: "nearest" });
  };
  const pick = async i => {
    const r = items[i];
    if (!r) return;
    closeModal();
    if (r.value === runGroupSel) return;
    const sel = document.getElementById("run-grp");
    if (!(await runSwitchGroup(r.value)) && sel) sel.value = runGroupSel;
  };
  qEl.addEventListener("input", () => { cur = 0; draw(); });
  qEl.addEventListener("keydown", e => {
    if (e.isComposing) return; // the IME's own Enter / arrows
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (items.length) { cur = (cur + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length; draw(); }
    } else if (e.key === "Enter" && !e.repeat && !e.ctrlKey) { e.preventDefault(); pick(cur); }
  });
  list.addEventListener("click", e => { const r = e.target.closest(".rgf-row"); if (r) pick(+r.dataset.i); });
  node.querySelector("#rgf-cancel").onclick = closeModal;
  draw();
}

// Backend messages that flow through untranslated get their known phrases
// mapped here (terr also converts embedded security-error fragments).
// The message cell: the warnings of a run that finished with refused
// commands come first (the log path is behind ログ表示 anyway).
function runMsg(st) {
  if (st.warnings && st.warnings.length) return "⚠ " + st.warnings.map(terr).join(" ／ ");
  return fmtRunMsg(st.message);
}
// A timeout of the expect engine — a prompt, a pager's --More--, a login
// step or a 待つ文字列 that never came: the raw message as the backend
// composes it ("expect timeout", with 機器の最後の表示 when something was
// shown, or a hop's プロンプトが出ませんでした). What fixes it is the OS
// type, not the device, so the row and the message dialog offer its editor.
function expectTimeoutMsg(msg) {
  return /expect timeout|機器の最後の表示|プロンプトが出ませんでした|待つ文字列/.test(String(msg || ""));
}
// The display name of an OS type key (the key itself when unknown).
function profileNameOf(key) {
  const p = (PROFILES || []).find(x => x.key === key);
  return p ? p.name : (key || "");
}
// Open the editor of the device's OS type (保存して接続確認へ is in there).
function editDeviceProfile(dev) {
  const prof = (INV.customProfiles || []).find(p => p.key === dev.osType);
  if (!prof) { toast(t("OS タイプ「{k}」のプロファイルが見つかりません（OSタイプ一覧タブで確認してください）", { k: profileNameOf(dev.osType) }), "err"); return; }
  editProfile(prof);
}
// A host-key mismatch of a jump host rather than of the device itself: the
// hop's number (1-based) as the message names it, "mine" for 自分の踏み台,
// null for the device's own key.
function hopKeyMismatch(msg) {
  const s = String(msg || "");
  if (!/ホストキーが前回接続時と異なります/.test(s)) return null;
  // After a 予備の経路 was tried, the failure in front is that route's (the
  // usual route's reason follows in brackets): the hop is read from it.
  // Only what stands before the mismatch is read: the route's name, which
  // follows it, may say 踏み台 too.
  const alt = altRouteFailure(s);
  if (alt) {
    const at = alt.head.indexOf("ホストキーが前回接続時と異なります");
    if (at < 0) return null;
    const h = alt.head.slice(0, at), k = /踏み台(\d+)段目/.exec(h);
    return /自分の踏み台/.test(h) ? "mine" : k ? parseInt(k[1], 10) : null;
  }
  if (/自分の踏み台/.test(s)) return "mine";
  const m = /踏み台(\d+)段目/.exec(s);
  return m ? parseInt(m[1], 10) : null;
}
// altRouteFailure splits the failure of a device none of whose routes got
// through (runner.AltRouteFailed): head is the last route's failure, route
// the number of that 予備の経路 of dev (1-based) and label its name as the
// backend names it (its own name, or 予備の経路N). route is 0 when dev has
// no such route or two of that name (which one is not known: nothing is
// done to either). null for any other message.
function altRouteFailure(msg, dev) {
  const s = String(msg || "");
  const at = s.indexOf(" でも接続できませんでした。通常の経路: ");
  if (at < 0) return null;
  const before = s.slice(0, at);
  let route = 0, label = "";
  ((dev && dev.altRoutes) || []).forEach((r, i) => {
    const l = (r.name || "").trim() || "予備の経路" + (i + 1);
    if (!before.endsWith("（" + l) || l.length < label.length) return;
    route = l === label ? 0 : i + 1;
    label = l;
  });
  if (!label) label = before.slice(before.lastIndexOf("（") + 1);
  return { head: before.slice(0, before.length - label.length - 1), route, label };
}
// Forget the pinned key of the jump host the message names, after a
// confirmation that spells out what that means. Resolves true when done.
async function forgetHopKeys(dev, msg) {
  const hop = hopKeyMismatch(msg);
  if (hop == null) return false;
  const mine = hop === "mine";
  if (typeof App().ClearHopHostKeys !== "function" || typeof App().ClearMyBastionHostKeys !== "function") {
    toast(t("この版では踏み台のホストキーを忘れる操作がありません"), "err");
    return false;
  }
  // A hop of a 予備の経路 is that route's (ClearRouteHopHostKeys).
  const alt = altRouteFailure(msg, devById(dev.id) || dev);
  const route = alt ? alt.route : 0;
  if (alt && !route && !mine) { toast(t("予備の経路が見つかりません"), "err"); return false; }
  const ok = await uiConfirm({
    title: t("踏み台のホストキーを忘れる"),
    message: (mine
      ? t("自分の踏み台のホストキーが前回接続時と変わっています。記録した鍵を忘れると、次の接続で新しい鍵を記録します。")
      : alt
        ? t("機器「<b>{n}</b>」の予備の経路「{r}」の踏み台 {k} 段目のホストキーが前回接続時と変わっています。記録した鍵を忘れると、次の接続で新しい鍵を記録します。", { n: esc(dev.name), r: esc(alt.label), k: hop })
        : t("機器「<b>{n}</b>」の踏み台 {k} 段目のホストキーが前回接続時と変わっています。記録した鍵を忘れると、次の接続で新しい鍵を記録します。", { n: esc(dev.name), k: hop }))
      + "<br>" + t("<b>踏み台を交換した／OSを再インストールした</b>場合だけ続けてください。心当たりがなければ、なりすましの可能性があるため続けずネットワーク管理者に確認してください。"),
    okLabel: t("踏み台を交換したので忘れる"),
    danger: true,
  });
  if (!ok) return false;
  try {
    if (mine) await App().ClearMyBastionHostKeys();
    else if (route) await App().ClearRouteHopHostKeys(dev.id, route, hop - 1);
    else await App().ClearHopHostKeys(dev.id, hop - 1);
    toast(t("踏み台のホストキーを忘れました。次の接続で新しい鍵を記録します"), "ok");
    return true;
  } catch (e) { toast(terr(e), "err"); return false; }
}
// The message as the table shows it: a finished device's log path (the
// whole absolute path took the column; ログ表示 is right beside it) becomes
// the file name; everything else as it is, the cell wrapping to two lines.
function runMsgShort(st) {
  const m = runMsg(st);
  if (st.phase === "done" && st.logPath && m === st.logPath) return m.split(/[\\/]/).pop();
  return m;
}
// The whole message of a row, in a dialog: a hint-laden error runs to two
// or three sentences, and hovering 300 rows one by one does not scale.
function showRunMessage(name) {
  const st = runState[name];
  if (!st) return;
  const dev = runDev(name);
  // The ways out of the two common failures, right here: a device that
  // logs in with its group's defaults is fixed in the group's dialog (not
  // in the device editor, whose fields are hidden then); a jump host whose
  // key changed is forgotten here (the device's own 許可 would not help).
  const grp = dev && dev.useGroupCreds && dev.group ? dev.group : "";
  const hop = !running && dev ? hopKeyMismatch(st.message) : null;
  const node = h(`<div>
    <h3>${esc(name)} <span class="muted" style="font-size:13px;font-weight:400">/ ${esc(statusLabel(st.phase))}</span></h3>
    <div style="font-size:14px;line-height:1.8;white-space:pre-wrap;word-break:break-word;max-height:60vh;overflow:auto">${esc(runMsg(st))}</div>
    ${grp && st.phase === "error" ? `<div class="muted" style="font-size:12px;margin-top:8px">${esc(t("この機器はグループ「{g}」の既定の認証情報でログインします。", { g: grp }))} <span class="link" id="rm-gcreds">${esc(t("グループ既定を編集…"))}</span></div>` : ""}
    ${hop != null ? `<div style="margin-top:8px"><button class="btn sm warn-outline" id="rm-hopkey">${esc(t("踏み台のホストキーを忘れる…"))}</button> <span class="muted" style="font-size:12px">${esc(t("踏み台を交換したときだけ。設定タブ（自分の踏み台）と機器の編集（踏み台カード）にも同じボタンがあります"))}</span></div>` : ""}
    ${!running && dev && st.phase === "error" && expectTimeoutMsg(st.message) ? `<div style="margin-top:8px"><button class="btn sm" id="rm-prof">${esc(t("この機器の OS タイプ「{p}」を編集…", { p: profileNameOf(dev.osType) }))}</button> <span class="muted" style="font-size:12px">${esc(t("ページャの解除・プロンプト・確認への自動応答は OS タイプで直します。保存後は「保存して接続確認へ」で試せます"))}</span></div>` : ""}
    <div class="modal-actions"><button class="btn" id="rm-close" autofocus>${esc(t("閉じる"))}</button><button class="btn primary" id="rm-copy">${esc(t("コピー"))}</button></div>
  </div>`);
  openModal(node, "mid");
  node.querySelector("#rm-close").onclick = closeModal;
  node.querySelector("#rm-copy").onclick = () => copyText(runMsg(st), t("コピーしました"));
  const gc = node.querySelector("#rm-gcreds");
  if (gc) gc.onclick = () => { closeModal(); groupCredsDialog(grp); };
  const pf = node.querySelector("#rm-prof");
  if (pf) pf.onclick = () => { closeModal(); editDeviceProfile(dev); };
  const hk = node.querySelector("#rm-hopkey");
  if (hk) hk.onclick = async () => {
    closeModal();
    if (runRowOtherStop(dev.name)) return;
    if (!(await forgetHopKeys(dev, st.message || ""))) return;
    // As the row's own button (review 2026-12-04 S-1).
    const p = rerunPlan([dev.name]);
    if (p.batch.length && (await confirmRerun(p.batch, "", p.own)) === false) return;
    rerunOneAfterKey(dev.name);
  };
}
// What the device showed during a failed 接続確認のみ (no log is written
// for a dry run, so this is the only place to read the hop's banner or the
// prompt the login stopped at).
function showRunOutput(name) {
  const st = runState[name];
  if (!st || !st.output) return;
  const node = h(`<div>
    <h3>${esc(t("接続確認の出力"))} <span class="muted" style="font-size:13px;font-weight:400">/ ${esc(name)}</span></h3>
    <div class="muted" style="font-size:12px;margin:-4px 0 8px">${esc(t("機器（踏み台）が表示した内容の末尾です。パスワードは伏せています。接続確認はログを残さないため、この画面を閉じると消えます"))}</div>
    <pre class="log-view" style="max-height:55vh">${esc(st.output)}</pre>
    <div class="modal-actions"><button class="btn" id="ro-close" autofocus>${esc(t("閉じる"))}</button><button class="btn primary" id="ro-copy">${esc(t("コピー"))}</button></div>
  </div>`);
  openModal(node, "wide");
  node.querySelector("#ro-close").onclick = closeModal;
  node.querySelector("#ro-copy").onclick = () => copyText(st.output, t("コピーしました"));
}

// 今回だけ入力: commands typed for one run, one per line (1-second pause).
// resolve(true) when entered, false when cancelled.
function adHocDialog() {
  return new Promise(resolve => {
    const node = h(`<div>
      <h3>${esc(t("今回だけ実行するコマンド"))}</h3>
      <p class="muted" style="font-size:13px;margin-top:-6px">${esc(t("1 行に 1 コマンド。対象の全機器に、機器ごとのコマンドセットの代わりにこのコマンドを送ります（待機は各 1 秒・保存はされません）。"))}</p>
      <div class="field"><textarea id="ah-text" style="min-height:200px" placeholder="show clock&#10;show ip interface brief">${esc(runAdHoc)}</textarea></div>
      <div class="modal-actions">
        <button class="btn" id="ah-cancel">${esc(t("キャンセル"))}</button>
        <button class="btn primary" id="ah-ok">${esc(t("決定"))}</button>
      </div>
    </div>`);
    openModal(node, "mid");
    const ta = node.querySelector("#ah-text");
    ta.focus();
    guardDiscard(node, "#ah-cancel", null, () => resolve(false));
    node.querySelector("#ah-ok").onclick = () => {
      const prev = runAdHoc;
      runAdHoc = ta.value;
      if (!runAdHocCommands().length) { runAdHoc = prev; toast(t("コマンドを入力してください"), "err"); return; }
      closeModal(); resolve(true);
    };
  });
}

// The word a 作業タイミング: 今回だけ入力 run is tagged with. The same
// rules as the words of the settings tab (the Go side checks them again,
// against the vault's own words, when the run starts).
function stageWordProblem(w) {
  if (!w) return t("語を入力してください");
  if ([...w].length > 32) return t("32 文字までです");
  for (const ch of w) if (ch <= " " || ch === String.fromCharCode(127) || "_\\/:*?\"<>|".includes(ch)) return t("空白・_ と \\ / : * ? \" < > | は使えません");
  if (w.endsWith(".")) return t("末尾にドットは使えません");
  return "";
}
function stageWordDialog() {
  return new Promise(resolve => {
    const node = h(`<div>
      <h3>${esc(t("今回だけの作業タイミング"))}</h3>
      <p class="muted" style="font-size:13px;margin-top:-6px">${esc(t("ログのフォルダ名とファイル名に付く語を入力します（例: 切替前・rollback）。実行履歴・比較タブにはこの語がそのまま出ます（作業前／作業後の自動の組み合わせには使われません）。保存はされません"))}</p>
      <div class="field"><input id="sw-text" maxlength="32" placeholder="${esc(t("切替前"))}" value="${esc(isCustomStage(runStage) ? runStage : runStageWord)}"></div>
      <div class="modal-actions">
        <button class="btn" id="sw-cancel">${esc(t("キャンセル"))}</button>
        <button class="btn primary" id="sw-ok">${esc(t("決定"))}</button>
      </div>
    </div>`);
    openModal(node, "mid");
    const inp = node.querySelector("#sw-text");
    inp.focus(); inp.select();
    guardDiscard(node, "#sw-cancel", null, () => resolve(false));
    const ok = () => {
      const w = inp.value.trim();
      const why = stageWordProblem(w);
      if (why) { toast(why, "err"); inp.focus(); return; }
      runStageWord = w; runStage = w;
      closeModal(); resolve(true);
    };
    node.querySelector("#sw-ok").onclick = ok;
    inp.onkeydown = e => { if (e.key === "Enter") { e.preventDefault(); ok(); } };
  });
}

// The developer-shaped fragments the Go side composes ("expect timeout",
// "login: waiting for …") read in Japanese on the Japanese UI; terr handles
// the English one.
const RUN_MSG_JA = [
  [/login: waiting for prompt: expect timeout/g, "ログイン後のプロンプトを待ちましたが、時間内に出ませんでした"],
  [/login: waiting for "([^"]*)": expect timeout/g, "ログイン中に「$1」を待ちましたが、時間内に出ませんでした"],
  [/^login: /g, "ログイン: "],
  [/command "([^"]*)": expect timeout/g, "コマンド「$1」の応答待ちがタイムアウトしました"],
  [/^command "([^"]*)": /g, "コマンド「$1」: "],
  [/expect timeout/g, "応答待ちタイムアウト"],
  [/\bsend: /g, "送信エラー: "],
];
function fmtRunMsg(m) {
  let s = terr(String(m || "")).replace(/context canceled/g, t("中止しました"));
  if (LANG === "ja") for (const [re, rep] of RUN_MSG_JA) s = s.replace(re, rep);
  return s;
}

function statusLabel(p) {
  return ({ queued: t("順番待ち"), off: t("対象外"), connecting: t("接続中"), login: t("ログイン中"),
    running: t("実行中"), saving: t("保存中"), done: t("完了"), error: t("エラー"), canceled: t("中止") }[p]) || p;
}

// The run's 作業タイミング, shown large and colour-coded in the run
// confirmation: the comparison picks its A/B by it, so a run tagged wrong
// (or not at all) is caught before it starts, not in the history tab.
function stageBanner(st) {
  if (!st) return `<span class="stage-banner stage-none"><span class="sb-label">${esc(t("作業タイミング"))}</span><span class="sb-value">${esc(t("指定なし"))}</span>
    <span class="sb-note">${esc(t("作業前後の比較で自動では選ばれません。必要ならキャンセルして、実行タブの「作業タイミング」を選んでください"))}</span></span>`;
  return `<span class="stage-banner stage-${esc(st === "work" ? "during" : isCustomStage(st) ? "custom" : st)}"><span class="sb-label">${esc(t("作業タイミング"))}</span><span class="sb-value">${esc(stageLabel(st))}</span></span>`;
}
function stageRunLabel(st) { return st ? t("▶ {s}として実行", { s: stageLabel(st) }) : t("▶ 実行"); }

async function startRun(dryRun) {
  // The previous run's 変数 check is not this run's (review 2026-12-04 B):
  // its command counts and texts were read for a run without one.
  runFillPreview = null;
  // Only the checked devices of the selected group run (RunSelected), so
  // checkbox states in other groups are never touched.
  const targets = runTargetDevices().map(d => d.name);
  if (!targets.length) {
    // The one-device view (戻す → 実行タブへ) lists a device whose 実行対象
    // box may be off: silence here looked like a dead button.
    if (runFilter.exact) toast(t("「{n}」の実行対象のチェックが外れています。チェックしてから ▶ を押してください", { n: runFilter.exact }), "warn");
    return;
  }
  const scope = (runGroupSel ? t("グループ「<b>{g}</b>」の ", { g: esc(runGroupLabel()) }) : "") + (runFilterActive() ? t("（絞り込み表示中の）") : "");
  // Rows of a run already on the table whose every target failed or was
  // cut short (the 状態: エラー filter, then ▶): the rows that finished
  // stay, as they do for ↻ — the run itself uses the toolbar as it is.
  const keepRows = runFilterActive() && Object.keys(runState).length > 0
    && targets.every(n => ["error", "canceled"].includes((runState[n] || {}).phase));
  // The request as the toolbar is now — the one asked about is the one
  // that runs, whatever the toolbar shows once the question is answered
  // (review 2026-12-04 B).
  const asked = runRequest(targets, !!dryRun);
  if (dryRun) {
    // A check that starts a clean table takes the real batch's failed /
    // not-yet-run rows and their ↻ with it: asked as ✕ 結果をクリア asks
    // (review 2026-12-10). A check's own failed rows go as before.
    const lose = keepRows ? 0 : unfinishedNames().filter(n => { const s = runState[n] || {}; return !s.dry || s.realPending; }).length;
    // Asked below anyway (a filter, 踏み台を使わない): said there, one question.
    const asks = runFilterActive() || runDirect;
    // OK starts the check: the button and the question say so (as ✕'s
    // 「クリアする」 it read as clearing only).
    if (lose && !asks && !await uiConfirm({
      title: t("実行結果のクリア"),
      message: t("前回の実行結果と再実行ボタン（失敗・中止 {n}台）は消えます。<br>クリアして、接続確認を始めますか？", { n: lose }),
      okLabel: t("⚡ 接続確認"),
      danger: true,
    })) return;
    // Nothing is sent and nothing is written: no question unless the run
    // is narrowed (a filter) or routed differently (踏み台を使わない).
    if (!runFilterActive() && !runDirect) { doRun(targets, true, false, keepRows, asked); return; }
    // The failed rows of this group's real batch, checked from the toolbar
    // (状態: エラー, then ⚡): as a row's ⚡ — the batch stays the one ↻
    // repeats, and a row that passes still owes its commands (review
    // 2026-12-05: it read 完了 and ↻ was gone, the commands never run).
    const overBatch = keepRows && !lastRunDry && !!lastRunReqHere();
    const ok = await uiConfirm({
      title: t("接続確認のみ"),
      message: t("{s}<b>{n} 台</b>に接続してログインまで確認します。<br>コマンドは送らず、ログも残しません。よろしいですか？", { s: scope, n: targets.length }) + directNote(asked.direct, targets)
        + (lose ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("⚠ 前回の実行結果と再実行ボタン（失敗・中止 {n}台）は消えます", { n: lose }))}</span>` : ""),
      okLabel: t("⚡ 接続確認"),
    });
    if (!ok) return;
    if (overBatch) rerunAsCheck(targets, asked);
    else doRun(targets, true, false, keepRows, asked);
    return;
  }
  // 変数 (fillrule.js): each device's commands with its values in are
  // shown before the run, and a device they cannot be filled in for is
  // left out of it (its box stays as it is).
  if (runFillNeeded(targets.map(runDev))) {
    const names = await runFillCheck(targets, scope, (req, ok) => {
      const noSet1 = ok.filter(n => reqCommandCount(req, runDev(n)) === 0);
      return (noSet1.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("⚠ 実行するコマンドが無い機器 {n} 台はログインのみで終わります（セット未割り当て・削除済み・空のセット。ログはログイン画面だけ）: {list}", { n: noSet1.length, list: noSet1.slice(0, 10).join(", ") + (noSet1.length > 10 ? " …" : "") }))}</span>` : "")
        + secretCommandNote(req, ok) + directNote(req.direct, ok);
    }, asked);
    if (names) doRun(names, false, false, keepRows, asked);
    return;
  }
  // Devices that would run no commands at all (no set assigned, none chosen
  // for this run) only log in and show 完了 — said before the run, not
  // discovered in an empty log afterwards.
  const req0 = asked;
  const noSet = targets.filter(n => reqCommandCount(req0, runDev(n)) === 0);
  // A set that types a password into a command line ({password} /
  // {enable}) sends it wherever that line points: named here, with the
  // note that such a run is logged masked whatever the setting says.
  const secretNote = secretCommandNote(req0, targets);
  // The notes both confirmations carry: devices with nothing to run (no
  // set, a deleted set, an empty one), a password in a command line, the
  // route (踏み台を使わない / 自分の踏み台 not registered).
  const noSetNote = noSet.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("⚠ 実行するコマンドが無い機器 {n} 台はログインのみで終わります（セット未割り当て・削除済み・空のセット。ログはログイン画面だけ）: {list}", { n: noSet.length, list: noSet.slice(0, 10).join(", ") + (noSet.length > 10 ? " …" : "") }))}</span>` : "";
  const extraNote = noSetNote + secretNote + directNote(asked.direct, targets);
  // A command set that changes the device (conf t / write / reload …) gets
  // its own warning with an explicit acknowledgement before anything runs.
  const adHocSel = runSetSel === RUN_ADHOC, setSel = runSetSel;
  const warnings = await App().CheckDangerousCommands(asked).catch(() => []);
  if (warnings && warnings.length) {
    if (!(await dangerConfirm(warnings, targets.length, scope, asked.stage, extraNote))) return;
  } else {
    const stage = (setSel ? `<br><span style="font-size:12px;color:var(--accent)">${esc(t("コマンド（今回のみ）: {s}", { s: adHocSel ? asked.adHoc.map(c => c.text).join(" / ") : setSel }))}</span>` : "");
    const ok = await uiConfirm({
      title: t("一括実行"),
      message: stageBanner(asked.stage) + t("{s}<b>{n} 台</b>に一括実行します。よろしいですか？", { s: scope, n: targets.length }) + stage + extraNote,
      okLabel: stageRunLabel(asked.stage),
    });
    if (!ok) return;
  }
  doRun(targets, false, false, keepRows, asked);
}

// The lines of the targets' command sets (or the typed commands) that
// expand a password, as a warning for the confirmation ("" when none).
function secretCommandNote(req, targets) {
  const hit = s => /\{password\}|\{enable\}/.test(s);
  const lines = [];
  if (req.adHoc && req.adHoc.length) {
    req.adHoc.filter(c => hit(c.text)).forEach(c => lines.push(t("（今回のみ入力したコマンド）") + ": " + c.text));
  } else {
    const names = [...new Set(targets.map(n => { const d = runDev(n); return req.commandSet || (d && d.commandSet) || ""; }).filter(Boolean))];
    names.forEach(nm => {
      const cs = (INV.commandSets || []).find(s => s.name === nm);
      (cs ? cs.commands || [] : []).filter(c => hit(c.text)).forEach(c => lines.push(nm + ": " + c.text));
    });
  }
  if (!lines.length) return "";
  return `<br><span style="font-size:12px;color:var(--warn)">${esc(t("🔒 パスワードを送るコマンド（{password} / {enable}）があります。この実行のログはパスワードを伏せて保存します: {list}", { list: lines.join(" ／ ") }))}</span>`;
}

// The warning shown before a batch whose command sets contain
// configuration-changing commands: every flagged command per device, and an
// acknowledgement checkbox that gates the run button.
function dangerConfirm(warnings, n, scope, stage, extraNote) {
  return new Promise(resolve => {
    // One block per set and the lines found in it (which lines, and why).
    // A set with variables sends each device its own text on those lines:
    // the block lists the texts, each with the devices it goes to, instead
    // of one block a device.
    const groups = new Map();
    warnings.forEach(w => {
      const hs = w.hits || [];
      const key = w.commandSet + "\u0000" + JSON.stringify(hs.map(x => [x.index, x.reason]));
      if (!groups.has(key)) groups.set(key, { set: w.commandSet, hits: hs.map(x => ({ index: x.index, reason: x.reason, texts: new Map() })), devices: [] });
      const g = groups.get(key);
      g.devices.push(w.device);
      hs.forEach((x, i) => { const m = g.hits[i].texts; if (!m.has(x.text)) m.set(x.text, []); m.get(x.text).push(w.device); });
    });
    const some = (list, max) => list.slice(0, max).join(", ") + (list.length > max ? t(" ほか {n} 台", { n: list.length - max }) : "");
    const textCell = texts => {
      const all = [...texts.entries()];
      if (all.length === 1) return esc(all[0][0]);
      return all.slice(0, 6).map(([x, ds]) => `<div>${esc(x)} <span class="muted" style="font-size:12px">— ${esc(some(ds, 3))}</span></div>`).join("")
        + (all.length > 6 ? `<div class="muted" style="font-size:12px">${esc(t("ほか {n} 通り（機器ごとに値が違います）", { n: all.length - 6 }))}</div>` : "");
    };
    const blocks = [...groups.values()].map(({ set, hits, devices }) => `
      <div class="warn-box">
        <div><b>${esc(t("コマンドセット「{s}」", { s: set === "（今回のみ入力したコマンド）" ? t(set) : set }))}</b> <span class="muted">${esc(t("— 対象 {n} 台: {d}", { n: devices.length, d: devices.slice(0, 10).join(", ") + (devices.length > 10 ? t(" ほか {n} 台", { n: devices.length - 10 }) : "") }))}</span></div>
        <table style="margin-top:6px"><tbody>
          ${hits.map(h => `<tr><td class="muted" style="padding:3px 8px 3px 0;width:36px">#${h.index + 1}</td><td class="mono dg-text" style="padding:3px 8px 3px 0">${textCell(h.texts)}</td><td class="muted" style="padding:3px 0;color:var(--warn)">${esc(t(h.reason))}</td></tr>`).join("")}
        </tbody></table>
      </div>`).join("");
    const node = h(`<div>
      <h3 style="color:var(--warn)">${esc(t("⚠ 設定を変更するコマンドが含まれています"))}</h3>
      ${stageBanner(stage || "")}
      <p style="font-size:14px;line-height:1.8;margin:4px 0 10px">${t("{s}<b>{n} 台</b>に一括実行します。次のコマンドは機器の設定や状態を<b>変更</b>します。実行前に内容を確認してください。", { s: scope, n })}</p>
      ${blocks}
      ${extraNote ? `<p style="font-size:14px;line-height:1.8;margin:4px 0 0">${extraNote}</p>` : ""}
      <label style="display:flex;align-items:center;gap:8px;cursor:pointer;margin-top:10px"><input type="checkbox" id="dg-ack" style="width:auto"> ${esc(t("変更を伴うことを理解したうえで実行します"))}</label>
      <div class="modal-actions">
        <button class="btn" id="dg-cancel">${esc(t("キャンセル"))}</button>
        <button class="btn danger" id="dg-ok" disabled>${esc(stage ? t("▶ {s}として変更を実行", { s: stageLabel(stage) }) : t("▶ 変更を実行"))}</button>
      </div>
    </div>`);
    openModal(node, "mid");
    const ack = node.querySelector("#dg-ack"), ok = node.querySelector("#dg-ok");
    ack.onchange = () => { ok.disabled = !ack.checked; };
    node.querySelector("#dg-cancel").onclick = () => { closeModal(); resolve(false); };
    ok.onclick = () => { if (!ack.checked) return; closeModal(); resolve(true); };
  });
}

// The actual batch kick-off (shared by 一括実行 / 接続確認のみ / 失敗のみ再実行).
// Only the named devices run (checkbox state is left untouched). partial
// keeps the rows of devices that already finished (失敗・中断のみ再実行).
let lastRunDry = false;
// The folder of the last finished batch (its logs together), for the
// 📂 button: handing over a run's logs used to mean opening the log root
// and finding the right date folder.
let lastRunDir = "";
// The last finished 作業後 batch ({dir, group}), for ⇄ 作業前と比較 on the
// heading: the comparison tab is opened with it as B and the group's
// newest 作業前 before it as A. Cleared with the results, as lastRunDir.
let lastRunAfter = null;
// The request of the last full run. A re-run (失敗・中断のみ / 鍵を許可して
// 再実行) repeats its choices — group, stage, command set, typed commands —
// not whatever the toolbar shows by then: switching the set to a change set
// and pressing ↻ used to send that set, unwarned.
let lastRunReq = null;
function reqCommandCount(req, d) {
  // A set with {{…}}: what the run's check filled in for the device.
  const fd = d && runFillPreview && runFillPreview[d.name];
  if (fd && fd.fill) return (fd.commands || []).length;
  if (req.adHoc && req.adHoc.length) return req.adHoc.length;
  const cs = (INV.commandSets || []).find(s => s.name === (req.commandSet || (d && d.commandSet)));
  return cs ? (cs.commands || []).length : 0;
}
// What a re-run sends: the last run's command choice and stage (not what
// the toolbar shows now), spelled out in its confirmation.
// names: the devices re-run, for the own-jump-host warning (it counted
// none without them, review 2026-11-23).
// own: the earlier batch these rows failed in (rerunPlan), when it is not
// the last one.
function rerunDetail(names, own) {
  // Only said of a re-run of this group's batch (rerunPlan): the request
  // it repeats is the one shown (review 2026-12-04 S-2).
  const r = (own ? runOwnHere(own) : lastRunReqHere()) || {};
  const dir = own ? own.dir : lastRunDir;
  if (lastRunDry) return `<br><span class="muted" style="font-size:12px">${esc(t("前回と同じく接続確認のみです（コマンドは送りません）"))}</span>` + directNote(r.direct, names);
  const cmds = r.adHoc && r.adHoc.length ? t("今回だけ入力: {s}", { s: r.adHoc.map(c => c.text).join(" / ") })
    : r.commandSet ? t("{s}（今回のみ）", { s: r.commandSet }) : t("機器ごとの設定どおり");
  const dirNote = dir ? `<br><span class="muted" style="font-size:12px">${esc(t("ログは前回と同じフォルダに保存します: {d}", { d: dir }))}</span>` : "";
  return `<br><span class="muted" style="font-size:12px">${esc(own ? t("失敗したときと同じ内容で実行します — コマンド: {c}", { c: cmds }) : t("前回と同じ内容で実行します — コマンド: {c}", { c: cmds }))}${r.stage ? esc(t(" ／ ") + t("作業タイミング: {s}", { s: stageLabel(r.stage) })) : ""}</span>` + dirNote + directNote(r.direct, names);
}

// A re-run passes the same change warning a first run does. Only for the
// batch rows of rerunPlan (a re-run of this group's batch); extra: more
// notes for the warning (the ⚡ rows left out, the rows a filter hides).
async function confirmRerun(names, extra = "", own) {
  const base = own ? runOwnHere(own) : lastRunReqHere();
  if (lastRunDry || !base) return null; // 接続確認のみ (or no batch here): nothing is sent
  const req = { ...base, names };
  const warnings = await App().CheckDangerousCommands(req).catch(() => []);
  if (warnings && warnings.length) {
    const scope = runGroupSel ? t("グループ「<b>{g}</b>」の ", { g: esc(runGroupLabel()) }) : "";
    // What the re-run sends (the batch's set, stage, folder, route), as the
    // plain question says it.
    return dangerConfirm(warnings, names.length, scope, req.stage, rerunDetail(names, own) + extra);
  }
  return null; // nothing to warn about: the caller asks its own question
}

// The batch a re-run repeats (lastRunReq), only while it is this group's
// run: a group switch, or a ⚡ in a group with no batch, never sends one
// group's batch to another group's devices of the same name (review
// 2026-12-04 S-2). null: no batch to repeat here.
function lastRunReqHere() { return runReqHere(lastRunReq); }
function runReqHere(r) {
  if (!r || !runGroupSel) return null;
  if ((r.group || "") !== runGroupName() || !!r.ungrouped !== (runGroupSel === RUN_UNGROUPED)) return null;
  return r;
}
// A row of an earlier batch than the last one (review 2026-12-05): the
// failed rows a narrowed ▶ left on the table (状態: エラー, some boxes off,
// then ▶ with another set or stage) used to be re-run by ↻ with the new
// batch's commands. Such a row carries own = { req, dir, seq }: the request
// and the folder of the real batch it failed (or was cut off) in, and that
// batch's number among the earlier ones (the newest has the highest). ↻
// and 鍵を許可して再実行 repeat that batch for it — never the last one.
// req is null when no real batch of this group is known for the row: it is
// not re-run for real at all. The backend keeps the same per row
// (RunRowMark.Req / Dir / Seq) for an unlock or a language switch.
// runOwnHere: own's request while it is this group's, else null.
function runOwnHere(own) { return own ? runReqHere(own.req) : null; }
// Two requests are the same batch: the same commands, stage and route.
function runSameBatch(a, b) {
  const cmds = r => JSON.stringify((r.adHoc || []).map(c => [c.text, c.pauseSec || 0, c.serialSec || 0]));
  return !!a && !!b && (a.stage || "") === (b.stage || "") && (a.commandSet || "") === (b.commandSet || "") && !!a.direct === !!b.direct && cmds(a) === cmds(b);
}
// A row is the device it ran on (row.id, the device's ID when the row's
// run started — the backend keeps it too, RunDone.IDs): true when the
// device of that name in the group is another one now. A failed row's
// device renamed, and another device given its name, used to get the
// batch's commands from ↻ (review 2026-12-05). Such a row is not re-run:
// it counts with the rows whose device is not found. A row without an ID
// (results an older build kept) is matched by name, as before.
function runRowOther(n) {
  const s = runState[n], d = runDev(n);
  return !!(s && s.id && d && d.id && d.id !== s.id);
}
// The buttons of such a row (its key's 許可して再実行) say the device is not
// found, as ↻ does, and do nothing: true when the row is another device's.
function runRowOtherStop(n) {
  if (!runRowOther(n)) return false;
  toast(t("再実行する {n} 台が、このグループに見つかりません（名前の変更・別グループへの移動・削除など）。▶ から実行してください", { n: 1 }), "warn");
  return true;
}
// run:done events applied so far: restoreRunFromBackend tells by it that
// the batch ended while its question to the backend was on the way.
let runDoneSeen = 0;
// The earlier batch a ↻ going now repeats (null: the last batch, a check,
// or no re-run): its end leaves 📂 / ⇄ and the last batch's folder alone.
let runOwn = null;
// A new batch starts over rows that stay on the table (targets: the rows
// it takes; prevReq / prevDry / prevDir: the batch until now, prevReq only
// when it is this group's).
function runBatchOver(targets, dryRun, prevReq, prevDry, prevDir) {
  const going = new Set(targets);
  let seq = 0;
  for (const k in runState) {
    const s = runState[k];
    if (!s) continue;
    if (s.realPending) {
      // Rows of an earlier batch owe the new one nothing. A row left out
      // of it keeps its ⚡ result, but no longer says ↻ runs its commands
      // (review 2026-12-04 3rd B).
      const message = s.message === t("接続・ログイン OK・コマンドはまだ実行していません（↻ で実行）") ? t("接続・ログイン OK（コマンドは送っていません）") : s.message;
      runState[k] = { ...s, realPending: false, message, own: undefined };
    } else if (!dryRun && !going.has(k) && !s.dry && !s.own && !s.unknown && ["error", "canceled"].includes(s.phase)) {
      // A failed row the new real batch leaves out: it stays a row of the
      // batch it failed in.
      if (!seq) seq = 1 + Math.max(0, ...Object.values(runState).map(x => (x && x.own && x.own.seq) || 0));
      runState[k] = { ...s, own: prevReq && !prevDry ? { req: prevReq, dir: prevDir || "", seq } : { req: null, dir: "", seq: 0 } };
    }
  }
}
// How a re-run of rows goes (review 2026-12-04 S-1): a row a row's ⚡ left
// (its dry mark, while the batch itself was not a check) is checked again
// as that ⚡ did — never run for real; the other rows repeat the batch.
// check: rows to check again; batch: rows to re-run with the batch's
// request (lastRunDry: a check batch re-runs as a check, as before);
// none: batch rows with no batch of this group to repeat (not run).
// One re-run repeats one batch (review 2026-12-05): the rows of the last
// batch go first; with none of those, the rows of the newest earlier batch
// (own: that batch, see runOwnHere). later: rows of other earlier batches,
// left for the next ↻ — the question says how many. Batches are never mixed
// in one run: each question names one set and one stage, and nothing
// starts on its own after it.
// Left out of every re-run: a row whose name is another device's now
// (runRowOther; in none), and — from the real side — a row a batch that
// stopped on an internal error left unfinished (unsure: nobody knows how
// far its commands went, so ↻ does not send them again; ▶ does, asked).
function rerunPlan(all) {
  const req = lastRunReqHere();
  const other = all.filter(runRowOther);
  const names = all.filter(n => !runRowOther(n));
  if (lastRunDry) return req ? { check: [], batch: names, none: other, later: [], unsure: [] } : { check: names, batch: [], none: other, later: [], unsure: [] };
  // A row of this group's batch that a ⚡ checked afterwards (realPending)
  // still owes the batch's commands: it re-runs with the batch while that
  // batch is this group's; without one it is checked, never run for real
  // (review 2026-12-04 2nd A-3).
  const isCheck = n => { const s = runState[n] || {}; return !!s.dry && !(s.realPending && req); };
  const check = names.filter(isCheck);
  const isUnsure = n => !!(runState[n] || {}).unknown;
  const unsure = names.filter(n => !isCheck(n) && isUnsure(n));
  const rest = names.filter(n => !isCheck(n) && !isUnsure(n));
  if (!req) return { check, batch: [], none: other.concat(rest), later: [], unsure };
  const ownOf = n => (runState[n] || {}).own || null;
  const cur = rest.filter(n => !ownOf(n));
  const old = rest.filter(n => runOwnHere(ownOf(n)));
  const none = other.concat(rest.filter(n => ownOf(n) && !runOwnHere(ownOf(n))));
  if (cur.length) return { check, batch: cur, none, later: old, unsure };
  if (!old.length) return { check, batch: [], none, later: [], unsure };
  const own = old.map(ownOf).reduce((a, b) => (b.seq > a.seq ? b : a));
  return { check, batch: old.filter(n => ownOf(n).seq === own.seq), none, later: old.filter(n => ownOf(n).seq !== own.seq), unsure, own };
}
// What ↻ says of the rows an internal error left unfinished (rerunPlan).
function rerunUnsureText(n) {
  return t("内部エラーで結果が分からない {n} 台は含みません（ログを確かめてから ▶ で実行してください）", { n });
}
// A check of rows, run as the row's ⚡ runs it: from the toolbar as shown,
// the other rows' results kept, and the batch a later ↻ repeats put back
// once it has started.
// fixedReq: the request a toolbar ⚡ asked about (startRun).
async function rerunAsCheck(names, fixedReq) {
  const keepDry = lastRunDry, keepReq = lastRunReq;
  await doRun(names, true, false, true, fixedReq || null, true);
  lastRunDry = keepDry; lastRunReq = keepReq;
}
// The rows a re-run takes that the run tab's filter hides (↻ takes every
// unfinished row, shown or not): said in its confirmation (review
// 2026-12-04 B).
function rerunHiddenNote(names) {
  if (!runFilterActive()) return "";
  const shown = new Set(runVisible(runGroupDevices()).map(d => d.name));
  const n = names.filter(x => !shown.has(x)).length;
  return n ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("絞り込みで隠れている {n} 台も含みます", { n }))}</span>` : "";
}
// A key's 許可して再実行 (the device's own, or its jump host's) after the
// key is dealt with: as rerunPlan says for this one row.
function rerunOneAfterKey(name) {
  const p = rerunPlan([name]);
  if (p.check.length) return rerunAsCheck(p.check);
  if (p.batch.length) return doRun(p.batch, lastRunDry, true, false, null, false, p.own);
  if (p.unsure.length) { toast(rerunUnsureText(p.unsure.length), "warn"); return; }
  if (runRowOtherStop(name)) return;
  toast(t("「{n}」を再実行する前回の一括実行がありません。▶ か ⚡ から実行してください", { n: name }), "warn");
}

// fixedReq: the request startRun built and asked about (review 2026-12-04
// B): a toolbar changed between ▶ and its confirmation is not what runs.
// rowCheck: a row's ⚡ (or a re-check of ⚡ rows, rerunAsCheck): the batch
// before it stays the one ↻ repeats.
// own: the earlier batch a partial re-run repeats for its rows (rerunPlan),
// in place of the last one.
async function doRun(names, dryRun, partial, keepRows, fixedReq, rowCheck, own) {
  // A partial re-run repeats this group's batch only; with none to repeat
  // nothing is sent for real (review 2026-12-04 S-2) — a check goes on,
  // built from the toolbar as a row's ⚡ is.
  const base = partial ? (own ? runOwnHere(own) : lastRunReqHere()) : null;
  if (partial && !base && !dryRun) {
    toast(t("再実行する前回の一括実行がありません。▶ から実行してください"), "warn");
    return;
  }
  // A start the backend refuses (RunWith throws) puts the table back as it
  // was — the previous results and ↻ included.
  const keep = { rows: { ...runState }, req: lastRunReq, dry: lastRunDry, targets: runTargets, totals: runTotals, start: runStartMs, own: runOwn, dir: lastRunDir };
  // A full run starts from a clean table; a partial re-run (失敗・中断のみ)
  // resets only its own rows, so the devices that already finished keep
  // showing 完了 and their ログ表示 link. keepRows does the same for a
  // full run aimed at the failed rows (the 状態 filter, then ▶).
  if (!partial && !keepRows) for (const k in runState) delete runState[k];
  const targets = names;
  const req = base ? { ...base, names: targets, dryRun: !!dryRun }
    : fixedReq ? { ...fixedReq, names: targets, dryRun: !!dryRun } : runRequest(targets, dryRun);
  // A re-run of the batch's unfinished devices (↻, a row's 再実行) writes
  // its logs into the batch's own folder (RunRequest.retryDir), so one
  // night's logs are not split over two folders. lastRunDir is that
  // batch's folder: it is cleared with the results and on a group switch.
  // The backend falls back to a new folder (run:done retryFallback) when
  // it cannot append there.
  // A row of an earlier batch goes back into that batch's folder.
  const retryDir = own ? own.dir : lastRunDir;
  if (partial && retryDir && !dryRun) req.retryDir = retryDir; else delete req.retryDir;
  // A row's ⚡ and a ↻ go over the last batch in the copy the backend keeps
  // for an unlock or a language switch (RunRequest.merge): that copy used to
  // be these rows alone, and the batch's table and ↻ were gone after it
  // (review 2026-12-04 2nd B).
  if (partial || rowCheck) req.merge = true; else delete req.merge;
  // A new batch over rows that stay (keepRows): the backend's copy keeps
  // those rows too, each with the batch it failed in (RunRequest.keep).
  if (!partial && !rowCheck && keepRows) req.keep = true; else delete req.keep;
  // The real batch of this group a row's ⚡ checks a failed row of (read
  // before lastRunReq is set to the check's request below).
  const realBase = rowCheck && !lastRunDry ? lastRunReqHere() : null;
  // A new batch: rows of an earlier one owe it nothing any more — ↻ is
  // about the new batch now; the failed rows it leaves on the table stay
  // rows of the batch they failed in (runBatchOver).
  if (!partial && !rowCheck) runBatchOver(targets, !!dryRun, lastRunReqHere(), lastRunDry, lastRunDir);
  // A new real batch has no folder until it ends (run:done): the one
  // before it is not where its ↻ appends — a batch that stopped on an
  // internal error (no folder told) used to send its ↻ into the previous
  // batch's folder (review 2026-12-05).
  if (!partial && !rowCheck && !dryRun) lastRunDir = "";
  if (!partial) lastRunReq = req;
  lastRunDry = !!dryRun;
  runOwn = partial && !dryRun && own ? own : null;
  targets.forEach(n => {
    // dry: a check's row, told apart from the batch's (unfinishedNames).
    // keptLog: a finished row's log, back on the row once a ⚡ of it ends
    // (a check writes no log, so its last event would clear the link).
    // The row is this device's from here on (runRowOther); what a row of
    // that name said of another device is not carried over.
    const dev = runDev(n), was = runState[n] || {};
    const prev = was.id && dev && dev.id && dev.id !== was.id ? {} : was;
    const row = { phase: "queued", dry: !!dryRun };
    if (dev && dev.id) row.id = dev.id; else if (prev.id) row.id = prev.id;
    if (dryRun && prev.logPath) row.keptLog = prev.logPath;
    // realPending: a row of the real batch that failed or was cut off, now
    // checked by ⚡ — ↻ still runs the batch's commands on it, pass or fail
    // (review 2026-12-04 2nd A-3). A real re-run of it starts clean.
    // Not a row an internal error left unfinished (unknown): ↻ does not
    // send its commands again, whatever a ⚡ of it says.
    if (realBase && !prev.unknown && (prev.realPending || (!prev.dry && ["error", "canceled"].includes(prev.phase)))) row.realPending = true;
    // A row of an earlier batch stays that batch's: through a ⚡ of it
    // (while it still owes the commands) and through a re-run of it.
    if (dryRun ? (prev.own && row.realPending) : (partial && own)) row.own = dryRun ? prev.own : own;
    runState[n] = row;
  });
  cancelling = false;
  // For the overall ETA: how many commands each target will run (none on
  // a check: the estimate is the connections, not 計測中…).
  runTargets = targets.slice();
  runTotals = {};
  targets.forEach(n => {
    runTotals[n] = dryRun ? 0 : reqCommandCount(req, runDev(n));
  });
  runStartMs = Date.now();
  clearInterval(etaTimer);
  etaTimer = setInterval(updateEta, 1000);
  running = true;
  runPower = null;
  renderRun();
  try { await App().RunWith(req); }
  catch (e) {
    toast(t("実行開始に失敗") + ": " + terr(e), "err");
    running = false; cancelling = false;
    clearInterval(etaTimer); etaTimer = 0;
    for (const k in runState) delete runState[k];
    Object.assign(runState, keep.rows);
    lastRunReq = keep.req; lastRunDry = keep.dry; runTargets = keep.targets; runTotals = keep.totals; runStartMs = keep.start; runOwn = keep.own; lastRunDir = keep.dir;
    renderRun();
  }
}

// ---- overall ETA（予想残り時間） ----
let runTargets = [], runTotals = {}, runStartMs = 0, etaTimer = 0;

function fmtDur(sec) {
  sec = Math.max(0, Math.round(sec));
  if (sec < 60) return t("約{n}秒", { n: sec });
  const m = Math.floor(sec / 60), s = sec % 60;
  return s ? t("約{m}分{s}秒", { m, s }) : t("約{m}分", { m });
}

// Elapsed time so far, scaled by commands finished vs. commands left. Devices
// that ended (done/error) count as fully finished so a failed device doesn't
// inflate the estimate.
// Elapsed-per-command scaling went wrong whenever the run was not "every
// device busy with commands": connect/login time counted as command time,
// queued devices behind the parallel limit were ignored, and the configured
// pauses were averaged into the per-command cost. This instead estimates each
// device's remaining time (connect + login as learned from the devices that
// got through it, the exact remaining pauses, and the command time learned
// from finished commands), then lays the queued devices over the parallel
// slots in order, the way the backend does.
function computeEta() {
  if (!running) return "";
  const now = Date.now();
  const sum = arr => arr.reduce((a, b) => a + b, 0);
  let execSum = 0, execN = 0, connSum = 0, connN = 0, cmdsAhead = 0;
  for (const n of runTargets) {
    const st = runState[n] || {};
    const pauses = devPauses(n);
    if (st.connectAt && st.startedAt) { connSum += (st.startedAt - st.connectAt) / 1000; connN++; }
    if (st.phase === "running" && st.startedAt && (st.done || 0) > 0) {
      const done = Math.min(st.done, st.total || st.done);
      execSum += Math.max(0, (now - st.startedAt) / 1000 - sum(pauses.slice(0, done)));
      execN += done;
    } else if (["done", "error", "canceled"].includes(st.phase) && st.startedAt && st.finishedAt && (st.done || 0) > 0) {
      execSum += Math.max(0, (st.finishedAt - st.startedAt) / 1000 - sum(pauses.slice(0, st.done)));
      execN += st.done;
    }
    if (!["done", "error", "canceled"].includes(st.phase)) cmdsAhead += (runTotals[n] || 0);
  }
  if (cmdsAhead > 0 && execN === 0) return t("計測中…");
  const avgExec = execN ? execSum / execN : 0;
  const avgConn = connN ? connSum / connN : 5;
  const limit = (INV.settings || {}).maxParallel > 0 ? INV.settings.maxParallel : Infinity;
  const slots = [], queued = [];
  for (const n of runTargets) {
    const st = runState[n] || {};
    // No commands on this device (a 接続確認): no pauses to wait out either.
    const pauses = n in runTotals && runTotals[n] === 0 ? [] : devPauses(n);
    const full = avgConn + avgExec * (runTotals[n] || 0) + sum(pauses);
    switch (st.phase) {
      case "running": { const r = devEtaSec(n, st); slots.push(r == null ? avgExec * (st.total || 0) + sum(pauses) : r); break; }
      case "connecting": case "login":
        slots.push(Math.max(0, avgConn - (now - (st.connectAt || now)) / 1000) + avgExec * (runTotals[n] || 0) + sum(pauses)); break;
      case "saving": slots.push(1); break;
      case "queued": queued.push(full); break;
      default: break; // finished
    }
  }
  if (!slots.length && !queued.length) return fmtDur(0);
  if (limit === Infinity) return fmtDur(Math.max(0, ...slots, ...queued));
  while (slots.length < limit) slots.push(0);
  for (const d of queued) {
    let i = 0;
    for (let j = 1; j < slots.length; j++) if (slots[j] < slots[i]) i = j;
    slots[i] += d;
  }
  return fmtDur(Math.max(...slots));
}

function updateEta() {
  if (!running) { clearInterval(etaTimer); etaTimer = 0; }
  const el = document.getElementById("rc-eta");
  if (el) el.textContent = running ? computeEta() : "—";
  document.querySelectorAll(".pdev-eta").forEach(sp => {
    const eta = running ? devEta(sp.dataset.dev, runState[sp.dataset.dev] || {}) : "";
    sp.textContent = eta ? " " + eta : "";
  });
}

// ---- per-device 残り時間 ----
// Configured pauses of a device's command set, one per command (serial
// devices use the serial column).
function devPauses(name) {
  const d = runDev(name);
  const cs = d && runSetOf(d);
  if (!cs) return [];
  return (cs.commands || []).map(c => cs.pauseOff ? 0 : d.conn === "serial" ? (c.serialSec || 0) : (c.pauseSec || 0));
}

// Time until every remaining command of this device has finished. The
// configured pauses are known exactly; the time a command itself takes is
// learned from the ones already done on this device (elapsed since the
// command phase started, minus the pauses spent). Until the first command
// finishes there is nothing to learn from, so it says 計測中…. The part of
// the current command already spent is subtracted, so the figure counts
// down steadily instead of jumping at each command boundary.
function devEtaSec(name, st) {
  if (st.phase !== "running" || !st.total || !st.startedAt) return null;
  const pauses = devPauses(name);
  const done = Math.min(st.done || 0, st.total);
  if (done <= 0) return null;
  const sum = arr => arr.reduce((a, b) => a + b, 0);
  const elapsed = (Date.now() - st.startedAt) / 1000;
  const donePause = sum(pauses.slice(0, done));
  const avgExec = Math.max(0, (elapsed - donePause) / done);
  const planned = sum(pauses.slice(done)) + avgExec * (st.total - done);
  const spentInCurrent = Math.max(0, elapsed - (donePause + avgExec * done));
  return Math.max(0, planned - spentInCurrent);
}
function devEta(name, st) {
  if (st.phase !== "running" || !st.total || !st.startedAt) return "";
  const sec = devEtaSec(name, st);
  return t("残り {t}", { t: sec == null ? t("計測中…") : fmtDur(sec) });
}

// The tooltip of 作業中を区切る: the 作業中 folder the group's next
// interactive session would join (WorkCycleInfo: {dir, sessions, devices,
// since}; an empty dir = a new folder). Read after the render, so the
// toolbar never waits for the folder scan; an older backend keeps the
// generic tip.
function wireCutWorkTip(btn) {
  if (typeof App().WorkCycleInfo !== "function") return;
  const group = runGroupName(), sel = runGroupSel;
  App().WorkCycleInfo(group).then(info => {
    if (!btn.isConnected || sel !== runGroupSel) return; // the group changed meanwhile
    const head = t("次の対話接続から新しい作業中フォルダに記録します。");
    btn.dataset.tip = info && info.dir
      ? head + t("今は「{dir}」（{n} セッション・{d} 台）に続けて記録します", { dir: info.dir, n: info.sessions || 0, d: info.devices || 0 })
      : head + t("今は新しいフォルダから始まります");
  }).catch(() => { /* the generic tip stays */ });
}

// Re-run the devices the last batch left unfinished: failures, plus the
// ones 中止 interrupted or never started.
// Rows a row's ⚡ left are checked again, not run for real; with batch rows
// too, the batch rows go first and the ⚡ rows wait for the next ↻ (one
// batch runs at a time) — the confirmation says so (review 2026-12-04 S-1).
async function retryUnfinished() {
  const all = unfinishedNames();
  if (!all.length) return;
  // Rows whose device is no longer in this group by that name (renamed,
  // moved to another group, deleted, made GUI only): the backend runs none
  // of them, and a ↻ of only those ended as 0 台 「完了」 with the rows
  // left 順番待ち (review 2026-12-04 2nd B). Said, and left out.
  // So is a row whose name is another device's now (runRowOther).
  const have = new Set(runGroupDevices().map(d => d.name));
  const names = all.filter(n => have.has(n) && !runRowOther(n));
  const gone = all.length - names.length;
  if (!names.length) {
    toast(t("再実行する {n} 台が、このグループに見つかりません（名前の変更・別グループへの移動・削除など）。▶ から実行してください", { n: gone }), "warn");
    return;
  }
  const goneNote = gone ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("このグループに見つからない {n} 台（名前の変更・別グループへの移動・削除など）は含みません", { n: gone }))}</span>` : "";
  const p = rerunPlan(names);
  if (p.batch.length) {
    const left = p.check.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("⚡ の接続確認で失敗した {n} 台は含みません（終わってからもう一度 ↻ を押すと接続確認としてやり直します）", { n: p.check.length }))}</span>` : "";
    // Rows whose ⚡ passed: the batch's commands go to them now.
    const passed = p.batch.filter(n => (runState[n] || {}).phase === "done").length;
    const passedNote = passed ? `<br><span style="font-size:12px">${esc(t("⚡ で接続 OK になった {n} 台にも、前回のコマンドを実行します", { n: passed }))}</span>` : "";
    // Rows of other batches wait for the next ↻ (one batch a run).
    const laterNote = p.later.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(t("別の実行で失敗した {n} 台は含みません（終わってからもう一度 ↻ を押すと、その実行のコマンドで再実行します）", { n: p.later.length }))}</span>` : "";
    const unsureNote = p.unsure.length ? `<br><span style="font-size:12px;color:var(--warn)">${esc(rerunUnsureText(p.unsure.length))}</span>` : "";
    const extra = rerunHiddenNote(p.batch) + passedNote + left + laterNote + unsureNote + goneNote;
    const danger = await confirmRerun(p.batch, extra, p.own);
    if (danger === false) return;
    const ok = danger === true || await uiConfirm({
      title: t("失敗・中止のみ再実行"),
      message: t("失敗・中止した <b>{n} 台</b>のみ再実行します（完了済みはそのまま）。よろしいですか？", { n: p.batch.length }) + rerunDetail(p.batch, p.own) + extra,
      okLabel: t("↻ 再実行"),
    });
    if (!ok) return;
    doRun(p.batch, lastRunDry, true, false, null, false, p.own);
    return;
  }
  if (p.check.length) {
    const ok = await uiConfirm({
      title: t("失敗・中止のみ再実行"),
      message: t("失敗・中止した <b>{n} 台</b>の接続確認をやり直します（コマンドは送らず、ログも残しません）。よろしいですか？", { n: p.check.length })
        + directNote(runDirect, p.check) + rerunHiddenNote(p.check) + goneNote,
      okLabel: t("⚡ 接続確認"),
    });
    if (!ok) return;
    rerunAsCheck(p.check);
    if (p.unsure.length) toast(rerunUnsureText(p.unsure.length), "warn");
    else if (p.none.length) toast(t("再実行する前回の一括実行がありません。▶ から実行してください"), "warn");
    return;
  }
  if (p.unsure.length) { toast(rerunUnsureText(p.unsure.length), "warn"); return; }
  toast(t("再実行する前回の一括実行がありません。▶ から実行してください"), "warn");
}

function updateRunRow(name) {
  const body = document.getElementById("run-body");
  if (!body) return;
  const d = runDev(name);
  if (!d) return;
  const st = runState[name] || {};
  // Re-render just the run tab to reflect the change (simple + robust).
  const active = document.querySelector(".tab.active");
  if (active && active.id === "tab-run") renderRun();
}

function updateCounts() {
  const vals = Object.values(runState);
  const ok = vals.filter(s => s.phase === "done").length;
  const err = vals.filter(s => s.phase === "error").length;
  const run = vals.filter(s => ["connecting", "login", "running", "saving"].includes(s.phase)).length;
  const set = (id, v) => { const el = document.getElementById(id); if (el) el.textContent = v; };
  set("rc-ok", ok); set("rc-err", err); set("rc-run", run);
  updateEta();
}

// 中止 on a row: this device only, the rest of the batch goes on. A device
// in the middle of a command is cut off (its log so far is kept); one still
// waiting is not started. Either can be re-run with 失敗・中断のみ再実行.
async function stopDevice(name) {
  const st = runState[name] || {};
  const ok = await uiConfirm({
    title: t("この機器だけ中止"),
    message: st.phase === "queued"
      ? t("<b>{n}</b> は開始しません。ほかの機器はそのまま続けます。中止しますか？", { n: esc(name) })
      : t("<b>{n}</b> の実行を打ち切ります（送信中のコマンドは途中で切れます。ここまでのログは残ります）。ほかの機器はそのまま続けます。中止しますか？", { n: esc(name) }),
    okLabel: t("中止する"),
    danger: true,
  });
  if (!ok || !running) return;
  const cur = runState[name];
  if (!cur || ["done", "error", "canceled"].includes(cur.phase)) return;
  cur.stopping = true;
  renderRun();
  if (!(await App().CancelDevice(name).catch(() => false))) { cur.stopping = false; renderRun(); }
}

// The failed devices as a CSV table (export\run-results), to sort them out
// in Excel: in the group's order, with the 状態 and メッセージ as shown.
async function exportRunFailures() {
  const inGroup = runGroupDevices().map(d => d.name);
  const names = [...inGroup, ...Object.keys(runState).filter(n => !inGroup.includes(n))]
    .filter(n => runState[n] && runState[n].phase === "error");
  const rows = names.map(n => ({ device: n, status: statusLabel("error"), message: runMsg(runState[n]) }));
  try {
    const path = await App().ExportRunFailures(runGroupName(), lastRunDry, rows);
    if (await uiConfirm({ title: t("書き出しました"), message: `<span class="muted" style="font-size:12px">${esc(path)}</span>`, okLabel: t("フォルダを開く"), cancelLabel: t("閉じる") })) {
      try { await App().OpenExportFolder(path.slice(0, Math.max(path.lastIndexOf("\\"), path.lastIndexOf("/")))); } catch (e) { toast(terr(e), "err"); }
    }
  } catch (e) { toast(t("書き出し失敗") + ": " + terr(e), "err"); }
}

// ログ表示 opens the file in its own window (PalaTerm.exe --view), so it can
// sit beside the run table or another log instead of covering the app.
async function showLog(path) {
  try { await App().OpenLogWindow(path); }
  catch (e) { toast(t("ログを開けません") + ": " + terr(e), "err"); }
}

// live events from the backend
let runRenderPending = false;
// A click is a press and a release on the same element. During a busy run the
// table is rebuilt every frame, so the 画面 / ログ表示 / 中止 under the
// pointer was a new element by the release and the click never came. While a
// button is held on the run tab (since runHeld, ms) redraws wait, and the
// release brings them up to date — after the click has gone through. The
// 5-second cap covers a release that never arrives.
let runHeld = 0, runHeldRender = false;
document.addEventListener("mousedown", e => { if (e.target.closest && e.target.closest("#tab-run")) runHeld = Date.now(); }, true);
window.addEventListener("mouseup", () => {
  if (!runHeld) return;
  runHeld = 0;
  if (!runHeldRender) return;
  runHeldRender = false;
  setTimeout(() => {
    const active = document.querySelector(".tab.active");
    if (active && active.id === "tab-run" && !imeComposing) renderRun();
  }, 0);
}, true);
function wireEvents() {
  rt().EventsOn("run:event", ev => {
    const prev = runState[ev.device] || {};
    runState[ev.device] = { phase: ev.phase, message: ev.message,
      done: ev.phase === "running" ? (ev.done || 0) : prev.done,
      total: ev.phase === "running" ? (ev.total || 0) : prev.total,
      startedAt: ev.phase === "running" ? (prev.phase === "running" && prev.startedAt ? prev.startedAt : Date.now()) : prev.startedAt,
      // When the dial began and when the device finished: the overall ETA
      // learns connect+login time and per-command time from these.
      connectAt: ev.phase === "connecting" ? (prev.connectAt || Date.now()) : prev.connectAt,
      finishedAt: ["done", "error", "canceled"].includes(ev.phase) ? (prev.finishedAt || Date.now()) : prev.finishedAt,
      // Seconds left of the command's configured 待機. Absent on every other
      // event, which is what clears the countdown once the pause is over.
      waitSec: ev.waitSec || 0,
      // The log is written while the device runs, so ログ表示 is there from
      // the connection on; the last event says which file was kept (none
      // when nothing was read).
      logPath: ["done", "error", "canceled"].includes(ev.phase) ? (ev.logPath || prev.keptLog || "") : (ev.logPath || prev.logPath),
      // A check's row, and the log it had before the check (doRun).
      dry: prev.dry, keptLog: prev.keptLog, realPending: prev.realPending, own: prev.own, id: prev.id,
      // 中止 pressed on this row, until the device's last event.
      stopping: !["done", "error", "canceled"].includes(ev.phase) && !!prev.stopping };
    // Hundreds of devices send events in bursts: one re-render per frame.
    if (runRenderPending) return;
    runRenderPending = true;
    requestAnimationFrame(() => {
      runRenderPending = false;
      // Not under an IME composition in the filter box: the commit re-renders.
      if (imeComposing) return;
      // Not while a mouse button is held on the tab (see runHeld).
      if (runHeld && Date.now() - runHeld < 5000) { runHeldRender = true; return; }
      const active = document.querySelector(".tab.active");
      if (active && active.id === "tab-run") renderRun();
    });
  });
  rt().EventsOn("run:done", applyRunDone);
  // A bound method stopped on an internal error (recovered in the backend,
  // logged in data\error.log): what it was doing may not have happened.
  rt().EventsOn("app:internal-error", msg => toast(terr(msg) + " " + t("（操作は完了していない可能性があります）"), "err"));
}

// The end of a batch: the run:done event, or - for a page reloaded while the
// batch ran (ロック) and finished meanwhile - the results GetRunStatus kept.
function applyRunDone(payload) {
  if (!(payload && payload.restored)) runDoneSeen++;
  // Once per batch: after an unlock the results may come both from
  // GetRunStatus and from the run:done event right behind it.
  if (!running) return;
  running = false;
  clearInterval(etaTimer); etaTimer = 0;
  // Payload: {results, runDir, dryRun} (a bare array from older builds).
  const results = Array.isArray(payload) ? payload : (payload && payload.results) || [];
  const runDir = (payload && payload.runDir) || "";
  // A ↻ of an earlier batch's rows (runOwn): 📂, ⇄ and the folder the last
  // batch's own ↻ appends to stay the last batch's.
  const older = runOwn;
  runOwn = null;
  if (runDir && !older) lastRunDir = runDir; // 📂 この実行のフォルダ
  // A re-run that could not append to the batch's folder (retryDir) went
  // to a new one: said, since 📂 now opens that folder, not the batch's.
  if (payload && payload.retryFallback && runDir) setTimeout(() => toast(t("前回のフォルダに追記できなかったため、再実行のログは新しいフォルダに保存しました: {d}", { d: runDir }), "warn", { ms: 8000 }), 800);
  const wasDry = !!(payload && payload.dryRun);
  // Results kept across a lock after a row's ⚡ or a ↻ (RunDone.marks, only
  // in what GetRunStatus kept): the rows a ⚡ left, as doRun marked them.
  const marks = (payload && payload.marks) || {};
  // The device behind each row (RunDone.IDs; the request's in the event).
  const ids = (payload && (payload.ids || (payload.request && payload.request.ids))) || {};
  (results || []).forEach(r => {
    const prev = runState[r.device] || {};
    const mk = marks[r.device] || {};
    const rowDry = wasDry || !!mk.dry;
    const pending = prev.realPending || !!mk.realPending;
    const isDry = prev.dry != null ? prev.dry : rowDry;
    // The earlier batch the row failed in (RunRowMark.req): gone once a
    // real run of the row has passed.
    const own = prev.own || (mk.req ? { req: mk.req, dir: mk.dir || "", seq: mk.seq || 0 } : undefined);
    runState[r.device] = {
      phase: r.success ? "done" : (r.canceled ? "canceled" : "error"),
      message: r.success ? (r.logPath || (rowDry ? (pending ? t("接続・ログイン OK・コマンドはまだ実行していません（↻ で実行）") : t("接続・ログイン OK（コマンドは送っていません）")) : "")) : r.error,
      // A check writes no log: the row's log from before it stays (doRun).
      logPath: r.logPath || prev.keptLog || mk.keptLog || "",
      output: r.output || "",
      done: r.success ? prev.total : prev.done,
      total: prev.total,
      startedAt: prev.startedAt, connectAt: prev.connectAt, finishedAt: prev.finishedAt || Date.now(),
      warnings: r.warnings || [],
      dry: isDry,
      realPending: pending,
      own: r.success && !isDry ? undefined : own,
      id: prev.id || ids[r.device],
    };
  });
  // The earlier batch's re-run went to a new folder (retryFallback): its
  // rows' next ↻ appends there.
  if (older && runDir && runDir !== older.dir) for (const k in runState) {
    const s = runState[k];
    if (s && s.own && s.own.seq === older.seq) runState[k] = { ...s, own: { ...s.own, dir: runDir } };
  }
  // The batch stopped on an internal error (logged in data\error.log):
  // devices still shown as running did not finish.
  const internalErr = payload && payload.error ? terr(payload.error) : "";
  if (internalErr) {
    Object.keys(runState).forEach(k => {
      const s = runState[k];
      // unknown: how far the row's commands went is not known — ↻ leaves
      // it out of a real re-run (rerunPlan; review 2026-12-05). A row that
      // had ended is left as it ended. A connection check (dry) sent
      // no command, so nothing is unknown about it: the row keeps what it
      // owes, as a failed check does.
      if (s && s.phase !== "done" && s.phase !== "error" && s.phase !== "canceled") runState[k] = { ...s, phase: "error", message: internalErr, unknown: !(wasDry || s.dry) };
    });
  }
  const wasCancel = cancelling;
  cancelling = false;
  const active = document.querySelector(".tab.active");
  if (active && active.id === "tab-run") renderRun();
  // Clear the "実行中" notice on the settings tab (unless mid-edit).
  else if (active && active.id === "tab-settings" && !settingsDirty && !myLoginsDirty) renderSettings();
  // Results the backend kept across a lock (restoreRunFromBackend): back on
  // the table, without the completion toasts of a run that just ended. The
  // stage is not moved on again (the page's storage kept the moved one).
  if (payload && payload.restored) {
    // ⇄ 作業前と比較 for a 作業後 batch, as for one that ends on the page.
    const stage = lastRunReq ? (lastRunReq.stage || "") : "";
    if (!wasDry && !wasCancel && !internalErr && stage === "after" && runDir) {
      lastRunAfter = { dir: runDir, group: (lastRunReq && lastRunReq.group) || "" };
      if (active && active.id === "tab-run") renderRun();
    }
    // quiet: the batch under a ⚡ / ↻ still going (restoreRunFromBackend).
    if (!payload.quiet) toast(t("ロック前の一括実行の結果を表に戻しました"), "ok");
    return;
  }
  if (internalErr) {
    toast(t("一括実行が内部エラーで止まりました") + ": " + internalErr, "err");
    return;
  }
  // The stage stays as chosen: a finished 作業前 run used to move the
  // select on to 作業後, and 作業後 back to 指定なし — dropped in v1.9.35
  // (the field asked for the value it set to stay put). A re-run of
  // failures goes by the stage of its batch (lastRunReq).
  const ranStage = older ? "" : lastRunReq ? (lastRunReq.stage || "") : runStage;
  if (wasCancel) {
    const v = Object.values(runState);
    toast(t("中止しました（完了 {a}・失敗 {b}・中止/未実行 {c}）", {
      a: v.filter(s => s.phase === "done").length, b: v.filter(s => s.phase === "error").length, c: v.filter(s => s.phase === "canceled").length }), "ok");
  } else if (wasDry) {
    const v = Object.values(runState);
    toast(t("接続確認が完了しました（OK {a}・失敗 {b}）", { a: v.filter(s => s.phase === "done").length, b: v.filter(s => s.phase === "error").length }), "ok");
  } else if (ranStage === "after" && runDir) {
    // The heading's ⇄ 作業前と比較 goes with this batch (drawn by the
    // renderRun below).
    lastRunAfter = { dir: runDir, group: (lastRunReq && lastRunReq.group) || (runGroupSel === RUN_UNGROUPED ? "" : runGroupSel) || "" };
    if (active && active.id === "tab-run") renderRun();
    toast(t("実行が完了しました。「⇄ 作業前と比較」で作業前のログと比較できます"), "ok", { ms: 6000 });
  } else toast(t("実行が完了しました"), "ok");
  // Refused commands are easy to miss in a long table: say so once more.
  const warned = Object.values(runState).filter(s => s.warnings && s.warnings.length).length;
  if (warned && !wasDry) setTimeout(() => toast(t("⚠ {n} 台で機器に拒否されたコマンドがあります（状態列の「警告」）", { n: warned }), "err"), 1500);
}

// ---- Log Settings tab ----

// True while the settings form has edits that were not saved yet.
let settingsDirty = false;
// The 自分の踏み台認証 panel is saved on its own (SaveBastionLogins).
let myLoginsDirty = false;

// Gate for leaving the settings tab (called by switchTab / lock in app.js):
// warns before unsaved edits are silently lost.
async function canLeaveSettings(nextTab) {
  const active = document.querySelector(".nav-btn.active");
  if (!active || active.dataset.tab !== "settings" || nextTab === "settings" || !(settingsDirty || myLoginsDirty)) return true;
  // The button says what happens next: leave the tab, lock, or switch the language.
  const ok = await uiConfirm({
    title: t("未保存の変更"),
    message: nextTab === "lock" ? t("設定に保存されていない変更があります。<br>保存せずにロックしますか？")
      : nextTab === "lang" ? t("設定に保存されていない変更があります。<br>保存せずに言語を切り替えますか？")
      : t("設定に保存されていない変更があります。<br>保存せずに移動しますか？"),
    okLabel: nextTab === "lock" ? t("破棄してロック") : nextTab === "lang" ? t("破棄して切り替える") : t("破棄して移動"),
    danger: true,
  });
  if (ok) settingsDirty = myLoginsDirty = false;
  return ok;
}

function renderSettings() {
  const root = document.getElementById("tab-settings");
  const s = INV.settings || {};
  root.innerHTML = `
    <div class="page-head"><div><div class="page-title">${esc(t("設定"))}</div>
      <div class="page-sub">${esc(t("一括実行・ログ保存・自動ロックの共通設定"))}</div></div></div>
    <div class="panel" style="padding:22px;max-width:620px">
      ${running ? `<div class="info-box" style="margin:0 0 16px">${esc(t("▶ 一括実行中です。実行中のバッチは開始時点の設定で動くため、ここでの変更は次回の実行から反映されます"))}</div>` : ""}
      <div class="grid-2">
        <div class="field"><label>${esc(t("最大並列数（0=無制限）"))}</label><input id="set-par" type="number" value="${s.maxParallel ?? 10}"></div>
        <div class="field"><label>${esc(t("接続タイムアウト（秒）"))}</label><input id="set-ct" type="number" value="${s.connectTimeout ?? 20}"></div>
      </div>
      <div class="grid-2">
        <div class="field"><label>${esc(t("コマンドタイムアウト（秒）"))}</label><input id="set-cmt" type="number" value="${s.commandTimeout ?? 30}"></div>
        <div class="field"><label>${esc(t("ログイン待ち（秒・0 = コマンドタイムアウトと同じ）"))}${hintI(t("踏み台の通過・ユーザー名とパスワードの質問・最初のプロンプトを待つ上限です。応答しない機器を早めに「ログイン失敗」にしたいときだけ短くしてください。コマンドの待ち時間（コマンドタイムアウト）は変わりません"))}</label><input id="set-login" type="number" min="0" value="${s.loginTimeout || 0}"></div>
      </div>
      <div class="grid-2">
        <div class="field"><label>${esc(t("予備の経路へ切り替えるまでの待ち（秒）"))}${hintI(t("予備の経路がある機器で、踏み台から機器へのジャンプに応答がないとき（telnet が Trying のまま・ssh が何も表示しない）、この秒数（3 秒未満は 3 秒）で通常の経路をあきらめて予備の経路へ進みます。SSH の準備に時間がかかる機器で早く切り替わりすぎるときは長くしてください。予備の経路が無い機器の待ち方は変わりません"))}</label><input id="set-alt" type="number" min="1" value="${s.altRouteWait || 5}"></div>
      </div>
      <div class="field"><label>${esc(t("貼り付けの行間待ち（ミリ秒）"))}${hintI(t("複数行を貼り付けたとき、1 行送るごとに待つ時間です。9600bps のコンソールに一度に流すと文字が欠けるため、シリアルは既定で 100 ミリ秒待ちます。1 文字ずつの打鍵や Enter だけの送信は待ちません。0 で待ちません"))}</label>
        <div class="row-inline" style="gap:14px;flex-wrap:wrap;align-items:center">
          <span class="muted" style="font-size:12px;white-space:nowrap">${esc(t("シリアル"))}</span><input id="set-pd-ser" type="number" min="0" max="5000" style="width:110px" value="${(s.pasteLineDelayMs || 0) < 0 ? 0 : (s.pasteLineDelayMs || 100)}">
          <span class="muted" style="font-size:12px;white-space:nowrap">SSH・Telnet</span><input id="set-pd-net" type="number" min="0" max="5000" style="width:110px" value="${s.pasteLineDelayNetMs || 0}">
        </div></div>
      <div class="grid-2">
        <div class="field"><label>${esc(t("ログ保存フォルダ"))}${hintI(t("※ログ保存フォルダに相対パス（例: logs）を指定した場合、PalaTerm.exe と同じフォルダが基準になります"))}</label>
          <div class="row-inline" style="gap:6px">
            <input id="set-dir" style="flex:1" value="${esc(s.logDir || "logs")}">
            <button class="btn sm" id="set-dir-pick" type="button">${esc(t("参照…"))}</button>
          </div></div>
      </div>
      <div class="grid-2">
        <div class="field"><label><span data-tip="${esc(t("実行ごとに作るフォルダの名前です。使える変数は {date} {time} {hhmm} {group} {stage}（例: {date}_{group}_{stage}）。同名のフォルダが既にあれば _2, _3 … が付きます"))}">${esc(t("ログフォルダ名テンプレート ⓘ"))}</span></label>
          <input id="set-dtmpl" value="${esc(s.logDirTemplate || "{date}_{time}_{group}_{stage}")}"></div>
        <div class="field"><label>${esc(t("ログファイル名テンプレート"))}</label>
          <input id="set-tmpl" value="${esc(s.logNameTemplate || "{host}_{site}_{role}_{stage}_{date}_{time}.txt")}"></div>
      </div>
      <div class="field"><label><span data-tip="${esc(t("作業タイミングごとに {stage} へ入る文字列です。フォルダ名・ファイル名に付きます。空欄なら既定（before / work / after / reserve / Current）。改名しても、以前の既定語で作られたフォルダは実行履歴・比較タブでそのまま判別されます"))}">${esc(t("ログ名に付く作業タイミングの語 ⓘ"))}</span></label>
        <div style="display:grid;grid-template-columns:1fr 1fr;gap:8px 16px">
          <div class="row-inline" style="gap:6px"><span class="muted" style="font-size:12px;white-space:nowrap">${esc(t("作業前（before）"))}</span><input id="set-st-before" style="flex:1" placeholder="before" value="${esc(s.stageTokenBefore || "before")}"></div>
          <div class="row-inline" style="gap:6px"><span class="muted" style="font-size:12px;white-space:nowrap">${esc(t("作業中（work）"))}</span><input id="set-st-work" style="flex:1" placeholder="work" value="${esc(s.stageTokenWork || "work")}"></div>
          <div class="row-inline" style="gap:6px"><span class="muted" style="font-size:12px;white-space:nowrap">${esc(t("作業後（after）"))}</span><input id="set-st-after" style="flex:1" placeholder="after" value="${esc(s.stageTokenAfter || "after")}"></div>
          <div class="row-inline" style="gap:6px"><span class="muted" style="font-size:12px;white-space:nowrap" data-tip="${esc(t("予約のログフォルダ名と、作業タイミングを指定していない予約のログファイル名に付きます"))}">${esc(t("予約（reserve）"))}</span><input id="set-st-sched" style="flex:1" placeholder="reserve" value="${esc(s.stageTokenSchedule || "reserve")}"></div>
          <div class="row-inline" style="gap:6px"><span class="muted" style="font-size:12px;white-space:nowrap" data-tip="${esc(t("作業タイミングを「指定なし」で実行したときのログファイル名に付きます（フォルダ名には付きません）"))}">${esc(t("指定なし（Current）"))}</span><input id="set-st-none" style="flex:1" placeholder="Current" value="${esc(s.stageTokenNone || "Current")}"></div>
        </div></div>
      <div class="field"><label><span data-tip="${esc(t("同じグループの対話接続（端末窓）のログを、前のセッションからこの時間以内なら同じ「作業中」フォルダに続けて記録します（1〜168 時間。空欄なら 12 時間）。作業前の一括実行で新しいフォルダに切り替わり、作業後の一括実行で閉じます。実行タブの「作業中を区切る」でいつでも区切れます"))}">${esc(t("作業中をまとめる時間（時間） ⓘ"))}</span></label>
        <div class="row-inline" style="gap:14px;flex-wrap:wrap;align-items:center">
          <input id="set-join-h" type="number" min="1" max="168" placeholder="12" style="width:110px" value="${(s.workJoinHours || 0) > 0 ? s.workJoinHours : ""}" ${(s.workJoinHours || 0) < 0 ? "disabled" : ""}>
          <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal"><input id="set-join-off" type="checkbox" ${(s.workJoinHours || 0) < 0 ? "checked" : ""}> ${esc(t("まとめない（窓ごとに別フォルダ）"))}</label>
        </div></div>
      <div class="grid-2">
        <div class="field"><label><span data-tip="${esc(t("マウス・キーボード操作がこの時間なければ自動でロックします（一括実行中も。実行は続き、解除すると表に戻ります）。0 で無効"))}">${esc(t("アイドル時の自動ロック（分・0=無効） ⓘ"))}</span></label>
          <input id="set-lock" type="number" min="0" value="${s.autoLockOff ? 0 : (s.autoLockMin > 0 ? s.autoLockMin : 30)}"></div>
        <div class="field"><label><span data-tip="${esc(t("オンにすると、機器のパスワード・enable パスワード・踏み台のパスワードがログ内に現れた箇所を **** に置き換えて保存します。show running-config 内のユーザー名などに同じ文字列があるとそこも置き換わり、ログが機器の設定と一致しなくなるため既定はオフです。機器は入力したパスワードをエコーしないので、オフでも入力値はログに残りません。コマンドセットの行に {password} / {enable} を書いた場合だけは機器がその行をエコーするため、オフでもそのログはマスクされます"))}">${esc(t("ログ内のパスワードをマスクする ⓘ"))}</span></label>
          <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal"><input id="set-mask" type="checkbox" ${s.maskLogSecrets ? "checked" : ""}> ${esc(t("パスワードを **** に置き換えて保存（既定: オフ）"))}</label></div>
      </div>
      <div class="field"><label><span data-tip="${esc(t("端末窓で右クリックしたときの動作です（Tera Term の［その他の設定］-［コピーと貼り付け］と同じ 2 項目）。どちらもオフなら、右クリックですぐに貼り付けます（既定）。「無効にする」がオンなら、もう一方は無視されます。変更は、このあと開く対話窓から反映されます"))}">${esc(t("対話窓の右クリック ⓘ"))}</span></label>
        <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal"><input id="set-rc-off" type="checkbox" ${s.rightClickPasteOff ? "checked" : ""}> ${esc(t("マウス右ボタンでの貼り付けを無効にする"))}</label>
        <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal;margin-top:4px"><input id="set-rc-confirm" type="checkbox" ${s.rightClickPasteConfirm ? "checked" : ""}> ${esc(t("マウス右ボタンでの貼り付けを確認する（メニューの「貼り付け」で貼り付け）"))}</label></div>
      <div class="field"><label><span data-tip="${esc(t("機器一覧・実行タブの「並べて接続」で開いた窓を、最初から同時入力オンにするかどうかです。オフ（既定）なら、同時入力は各窓の「同時入力」ボタンで必要な窓だけオンにします。変更は、このあと開く窓から反映されます"))}">${esc(t("並べて接続の同時入力 ⓘ"))}</span></label>
        <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal"><input id="set-tile-bcast" type="checkbox" ${s.tiledBroadcast ? "checked" : ""}> ${esc(t("並べて接続した窓を同時入力オンで開く（既定: オフ）"))}</label>
        <label class="row-inline" style="gap:8px;cursor:pointer;font-weight:normal;margin-top:4px;align-items:flex-start"><input id="set-tile-keep" type="checkbox" ${s.tileKeepMain ? "checked" : ""} style="margin-top:3px"> <span data-tip="${esc(t("並べた端末窓がこの画面（実行タブ）を覆わないようにします。1 画面のときは右端にメイン窓の幅ぶんを空けて並べ、2 画面ならメイン窓と別の画面に並べます。変更は、このあと開く窓から反映されます"))}" class="hint-text">${esc(t("並べて接続でメイン窓の場所を空ける ⓘ"))}</span></label></div>
      <div class="muted" style="font-size:12px;margin-top:2px">${esc(t("テンプレートに使える変数（クリックでコピー）:"))}${hintI(t("フォルダ名のテンプレートには {date} {time} {hhmm} {group} {stage} だけが使えます。ファイル名にはすべての変数が使えます"))}</div>
      <table class="ph-table"><tbody>
        <tr><td class="mono">{host}</td><td>${esc(t("機器名"))}</td><td class="mono">{date}</td><td>${esc(t("日付（yyyymmdd）"))}</td></tr>
        <tr><td class="mono">{ip}</td><td>${esc(t("IPアドレス"))}</td><td class="mono">{time}</td><td>${esc(t("時刻（hhmmss）"))}</td></tr>
        <tr><td class="mono">{os}</td><td>${esc(t("OS種別"))}</td><td class="mono">{hhmm}</td><td>${esc(t("時刻（hhmm）"))}</td></tr>
        <tr><td class="mono">{group}</td><td>${esc(t("グループ名"))}</td><td class="mono">{site}</td><td>${esc(t("拠点名"))}</td></tr>
        <tr><td class="mono">{role}</td><td colspan="3">${esc(t("役割（機器編集の「役割（任意）」。空なら詰められます）"))}</td></tr>
        <tr><td class="mono">{stage}</td><td colspan="3">${esc(t("作業タイミングの付与文字列（既定: 作業前=before・作業中と対話接続=work・作業後=after・予約=reserve・指定なし=Current。上の欄で変更可。予約で指定なしのときは reserve）。テンプレートに無いときはファイル名の末尾に自動で付きます"))}</td></tr>
      </tbody></table>
      <div class="modal-actions"><button class="btn primary" id="set-save" data-tip="Ctrl+Enter">${esc(t("保存"))}</button></div>
    </div>
    <div class="panel" style="padding:22px;max-width:620px;margin-top:16px" id="my-bastion">
      <div style="font-weight:600;margin-bottom:4px">${esc(t("自分の踏み台"))}</div>
      <div class="muted" style="font-size:12px;margin-bottom:10px">${esc(t("人ごとに秘密鍵が違う社内の踏み台など（最大 5 段・手前から順）"))}${hintI(t("社内の踏み台など、人ごとに秘密鍵が違う踏み台を登録します（最大5段・外側＝手前から順に）。機器の編集で「自分の踏み台（設定タブ）を先に通る」にチェックした機器は、ここの踏み台を順に通ってから、機器ごとの踏み台・機器へ進みます。この PC の vault にだけ保存され、一式書き出し・CSV には入りません（機器には「使う」ことだけが保存されます）。"))}</div>
      <div id="mb-rows"></div>
      <button class="btn sm" id="mb-add" type="button" style="margin-top:6px">${esc(t("＋ 踏み台を追加"))}</button>
      ${(INV.myBastions || []).some(b => b.host) ? `<button class="btn sm warn-outline" id="mb-forget-keys" type="button" style="margin:6px 0 0 8px" data-tip="${esc(t("自分の踏み台のホストキーの記録を消します。踏み台を交換した（鍵が変わった）ときだけ。次の接続で新しい鍵を記録します"))}">${esc(t("この踏み台のホストキーを忘れる（交換したとき）"))}</button>` : ""}
      <div class="modal-actions"><button class="btn primary" id="mb-save" data-tip="Ctrl+Enter">${esc(t("保存"))}</button></div>
    </div>
    ${screenColorsPanelHTML()}
    <div class="panel" style="padding:22px;max-width:620px;margin-top:16px;border-color:var(--err)">
      <div style="font-weight:600;margin-bottom:4px;color:var(--err)">${esc(t("危険な操作"))}</div>
      <div class="muted" style="font-size:12px;margin-bottom:10px">${esc(t("すべてのデータを消して、はじめての起動の状態に戻します（ログと export は残ります）"))}${hintI(t("すべての機器・グループ・コマンドセット・OSタイププロファイル・マスターパスワードを削除して、はじめての起動の状態に戻します（ログと export フォルダは残ります）。マスターパスワードの入力と 2 回の確認があります。"))}</div>
      <button class="btn danger" id="set-reset" type="button">${esc(t("すべてのデータをリセット（初期化）"))}</button>
    </div>`;
  renderMyBastion();
  wireScreenColorsPanel();
  document.getElementById("set-reset").onclick = resetVaultFlow;
  const mbForget = document.getElementById("mb-forget-keys");
  if (mbForget) mbForget.onclick = async () => {
    if (typeof App().ClearMyBastionHostKeys !== "function") { toast(t("この版では踏み台のホストキーを忘れる操作がありません"), "err"); return; }
    const ok = await uiConfirm({
      title: t("踏み台のホストキーを忘れる"),
      message: t("自分の踏み台（全段）のホストキーの記録を消します。次の接続で新しい鍵を記録します。<br><b>踏み台を交換した／OSを再インストールした</b>場合だけ続けてください。心当たりがなければ、なりすましの可能性があるため続けずネットワーク管理者に確認してください。"),
      okLabel: t("踏み台を交換したので忘れる"),
      danger: true,
    });
    if (!ok) return;
    try { await App().ClearMyBastionHostKeys(); toast(t("踏み台のホストキーを忘れました。次の接続で新しい鍵を記録します"), "ok"); }
    catch (e) { toast(terr(e), "err"); }
  };

  // Track unsaved edits so tab switches can warn (see canLeaveSettings).
  settingsDirty = myLoginsDirty = false;
  ["set-par", "set-ct", "set-cmt", "set-login", "set-alt", "set-pd-ser", "set-pd-net", "set-dir", "set-tmpl", "set-dtmpl", "set-lock", "set-mask", "set-rc-off", "set-rc-confirm", "set-tile-bcast", "set-tile-keep", "set-st-before", "set-st-work", "set-st-after", "set-st-sched", "set-st-none", "set-join-h", "set-join-off"].forEach(id => {
    const el = document.getElementById(id);
    if (el) el.addEventListener("input", () => { settingsDirty = true; });
  });
  // まとめない greys the hours out (they are not used while it is on).
  const joinOff = document.getElementById("set-join-off");
  joinOff.onchange = () => { document.getElementById("set-join-h").disabled = joinOff.checked; };
  document.getElementById("set-dir-pick").onclick = async () => {
    try {
      const p = await App().PickLogDir();
      if (p) { document.getElementById("set-dir").value = p; settingsDirty = true; }
    } catch (e) { toast(t("選択失敗") + ": " + terr(e), "err"); }
  };
  // Click a placeholder cell to copy it to the clipboard.
  wireCopyCells(root);
  // Ctrl+Enter saves the panel being typed in, as in every editor.
  root.onkeydown = e => {
    if (e.key !== "Enter" || !(e.ctrlKey || e.metaKey) || e.isComposing || modalOpen()) return;
    e.preventDefault();
    if (e.repeat) return;
    const btn = e.target.closest && e.target.closest(".panel") && e.target.closest(".panel").querySelector(".modal-actions .btn.primary:not([disabled])");
    if (btn) btn.click();
  };
  document.getElementById("set-save").onclick = async () => {
    // The numbers: an empty field is its default, a value outside the range
    // is refused at the field (an empty 並列数 used to save as 0 = no limit,
    // an empty ロック as never, a timeout of 0 as a run that cannot wait).
    const num = (id, def, min, max, what) => {
      const el = document.getElementById(id);
      const raw = el.value.trim();
      const v = raw === "" ? def : Number(raw);
      if (!Number.isInteger(v) || v < min || v > max) {
        fieldError(el, t("{what}は {min}〜{max} の整数で入力してください（空欄なら {def}）", { what, min, max, def }));
        return null;
      }
      el.value = v; // an empty field shows the default it saves as
      return v;
    };
    const maxParallel = num("set-par", 10, 0, 200, t("最大並列数"));
    if (maxParallel === null) return;
    const connectTimeout = num("set-ct", 20, 1, 3600, t("接続タイムアウト"));
    if (connectTimeout === null) return;
    const commandTimeout = num("set-cmt", 30, 1, 3600, t("コマンドタイムアウト"));
    if (commandTimeout === null) return;
    const loginTimeout = num("set-login", 0, 0, 3600, t("ログイン待ち"));
    if (loginTimeout === null) return;
    const altRouteWait = num("set-alt", 5, 1, 3600, t("予備の経路へ切り替えるまでの待ち"));
    if (altRouteWait === null) return;
    // The field shows the wait that applies; it is stored as the backend
    // reads it (0 = the default 100 ms, -1 = none).
    const pdSer = num("set-pd-ser", 100, 0, 5000, t("貼り付けの行間待ち（シリアル）"));
    if (pdSer === null) return;
    const pdNet = num("set-pd-net", 0, 0, 5000, t("貼り付けの行間待ち（SSH・Telnet）"));
    if (pdNet === null) return;
    const lockMin = num("set-lock", 30, 0, 1440, t("自動ロック"));
    if (lockMin === null) return;
    const out = {
      maxParallel,
      connectTimeout,
      commandTimeout,
      loginTimeout,
      altRouteWait,
      pasteLineDelayMs: pdSer === 0 ? -1 : (pdSer === 100 ? 0 : pdSer),
      pasteLineDelayNetMs: pdNet,
      // Without the quotes Explorer's パスのコピー puts around it (the
      // backend also checks the folder can be made, and says why not).
      logDir: document.getElementById("set-dir").value.trim().replace(/^["']+|["']+$/g, "").trim() || "logs",
      logNameTemplate: document.getElementById("set-tmpl").value || "{host}_{site}_{role}_{stage}_{date}_{time}.txt",
      logDirTemplate: document.getElementById("set-dtmpl").value.trim() || "{date}_{time}_{group}_{stage}",
      // Empty = default (before / work / after); the backend validates.
      stageTokenBefore: document.getElementById("set-st-before").value.trim(),
      stageTokenWork: document.getElementById("set-st-work").value.trim(),
      stageTokenAfter: document.getElementById("set-st-after").value.trim(),
      stageTokenSchedule: document.getElementById("set-st-sched").value.trim(),
      stageTokenNone: document.getElementById("set-st-none").value.trim(),
    };
    out.autoLockOff = !(lockMin > 0);
    out.autoLockMin = lockMin > 0 ? lockMin : 30;
    out.maskLogSecrets = !!document.getElementById("set-mask").checked;
    out.rightClickPasteOff = !!document.getElementById("set-rc-off").checked;
    out.rightClickPasteConfirm = !!document.getElementById("set-rc-confirm").checked;
    out.tiledBroadcast = !!document.getElementById("set-tile-bcast").checked;
    out.tileKeepMain = !!document.getElementById("set-tile-keep").checked; // model.Settings.TileKeepMain (broadcast.go reads it)
    // model.Settings.WorkJoinHours: 0 = the default 12 hours, -1 = never
    // join (a folder per window), 1..168 = hours (the backend validates too).
    const joinRaw = document.getElementById("set-join-h").value.trim();
    const joinH = joinRaw === "" ? 0 : parseInt(joinRaw, 10);
    if (!document.getElementById("set-join-off").checked && (isNaN(joinH) || joinH < 0 || joinH > 168)) { toast(t("作業中をまとめる時間は 1〜168 の時間で入力してください（空欄なら 12 時間）"), "err"); return; }
    out.workJoinHours = document.getElementById("set-join-off").checked ? -1 : joinH;
    document.getElementById("set-dir").value = out.logDir;
    try { await App().SaveSettings(out); settingsDirty = false; await settingsPanelSaved(); toast(t("保存しました"), "ok"); }
    catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); }
  };
}

// After one of the settings tab's panels is saved: INV read again and the
// tab redrawn — unless the other panel holds edits not saved yet, which the
// redraw would throw away (then INV alone is renewed and the form stays;
// the saved panel's redraw is the caller's, when it has one).
async function settingsPanelSaved() {
  if (!(settingsDirty || myLoginsDirty)) { await refreshInventory(); return false; }
  INV = await App().GetInventory();
  if (!INV.devices) INV.devices = [];
  if (!INV.commandSets) INV.commandSets = [];
  return true;
}

// 自分の踏み台: the user's own jump host chain (model Inventory.MyBastions,
// up to 5 hops), gone through first by every device marked 自分の踏み台を
// 使う. Saved on its own (SaveMyBastions); rows without a host are dropped.
function renderMyBastion() {
  const panel = document.getElementById("my-bastion");
  if (!panel) return;
  let rows = (INV.myBastions || []).map(x => ({ ...x }));
  const host = panel.querySelector("#mb-rows");
  const collect = () => [...host.querySelectorAll("[data-mb-row]")].map(r => ({
    host: r.querySelector(".mb-host").value.trim(),
    method: r.querySelector(".mb-method").value,
    port: parseInt(r.querySelector(".mb-port").value, 10) || 0,
    username: r.querySelector(".mb-user").value.trim(),
    authMethod: r.querySelector(".mb-auth").value,
    password: r.querySelector(".mb-pw").value,
    keyFile: r.querySelector(".mb-key").value.trim(),
    keyPassphrase: r.querySelector(".mb-keypass").value,
    legacyAlgos: r.querySelector(".mb-legacy").checked,
    jumpCommand: r.querySelector(".mb-jump").value.trim(),
  }));
  const dirty = () => { myLoginsDirty = true; };
  const draw = () => {
    host.innerHTML = rows.length ? rows.map((b, i) => {
      const ssh = (b.method || "ssh") === "ssh", key = ssh && b.authMethod !== "password";
      return `<div class="card" data-mb-row style="padding:14px 16px;margin:10px 0">
        <div class="row-inline" style="justify-content:space-between;margin-bottom:8px">
          <b>${esc(t("{n}段目の踏み台", { n: i + 1 }))}</b>
          <button class="btn sm act-del" type="button" data-mb-rm="${i}">${esc(t("削除"))}</button></div>
        <div class="grid-3">
          <div class="field" style="margin-bottom:8px"><label>${esc(t("ホスト"))} <span class="req">${esc(t("必須"))}</span></label><input class="mb-host" value="${esc(b.host || "")}"></div>
          <div class="field" style="margin-bottom:8px"><label>${esc(t("接続方式"))}</label><select class="mb-method">
            <option value="ssh" ${ssh ? "selected" : ""}>SSH</option>
            <option value="telnet" ${ssh ? "" : "selected"}>Telnet</option></select></div>
          <div class="field" style="margin-bottom:8px"><label>${esc(t("ポート"))}</label><input class="mb-port" type="number" value="${esc(String(b.port || (ssh ? 22 : 23)))}"></div>
        </div>
        <div class="grid-3">
          <div class="field" style="margin-bottom:8px"><label>${esc(t("ユーザー"))}${i === 0 ? ` <span class="req">${esc(t("必須"))}</span>` : ""}</label><input class="mb-user" value="${esc(b.username || "")}"></div>
          <div class="field" style="margin-bottom:8px${ssh ? "" : ";display:none"}" data-mb-ssh><label>${esc(t("SSH認証"))}</label><select class="mb-auth">
            <option value="publickey" ${key ? "selected" : ""}>${esc(t("公開鍵"))}</option>
            <option value="password" ${key ? "" : "selected"}>${esc(t("パスワード"))}</option></select></div>
          <div class="field" style="margin-bottom:8px${key ? ";display:none" : ""}" data-mb-pw><label>${esc(t("パスワード"))}</label><input class="mb-pw" type="password" value="${esc(b.password || "")}"></div>
        </div>
        <div class="grid-2" data-mb-key ${key ? "" : 'style="display:none"'}>
          <div class="field" style="margin-bottom:8px"><label>${esc(t(i === 0 ? "秘密鍵ファイル（公開鍵認証時）" : "秘密鍵ファイル（SSH トンネル方式のときだけ。コマンドを打つ方式では手前の踏み台の上の鍵を使うので空欄のまま）"))}</label>
            <div class="row-inline" style="gap:6px"><input class="mb-key" style="flex:1" value="${esc(b.keyFile || "")}">
              <button class="btn sm mb-key-pick" type="button">${esc(t("参照…"))}</button></div></div>
          <div class="field" style="margin-bottom:8px"><label>${esc(t(i === 0 ? "鍵のパスフレーズ（任意）" : "鍵のパスフレーズ（コマンドを打つ方式では手前の踏み台の上の鍵のもの・任意）"))}</label><input class="mb-keypass" type="password" value="${esc(b.keyPassphrase || "")}"></div>
        </div>
        <div class="field" style="margin-bottom:8px${ssh ? "" : ";display:none"}" data-mb-ssh><label style="font-weight:normal"><input type="checkbox" class="mb-legacy" style="width:auto" ${b.legacyAlgos ? "checked" : ""}> ${esc(t("この踏み台にレガシー暗号を許可"))}</label></div>
        <div class="field" style="margin-bottom:0"><label>${esc(t("次ホップへのジャンプコマンド（空欄=標準。NW機器踏み台などコマンド形式が違う場合に指定）"))}</label>
          <input class="mb-jump mono" value="${esc(b.jumpCommand || "")}" placeholder="ssh {user}@{host}"></div>
      </div>`;
    }).join("") : `<div class="muted" style="font-size:12px">${esc(t("登録はありません"))}</div>`;
    host.querySelectorAll("input,select").forEach(el => { el.addEventListener("input", dirty); el.addEventListener("change", dirty); });
    host.querySelectorAll("[data-mb-rm]").forEach(b => b.onclick = () => { rows = collect(); rows.splice(+b.dataset.mbRm, 1); dirty(); draw(); });
    host.querySelectorAll(".mb-auth").forEach(sel => sel.onchange = () => {
      const r = sel.closest("[data-mb-row]"), key = sel.value === "publickey";
      r.querySelector("[data-mb-pw]").style.display = key ? "none" : "";
      r.querySelector("[data-mb-key]").style.display = key ? "" : "none";
      const inp = r.querySelector(".mb-key");
      if (key && !inp.value && (INV.settings || {}).lastKeyFile) inp.value = INV.settings.lastKeyFile;
      dirty();
    });
    // Telnet: a password only (no SSH auth choice, key or ciphers).
    host.querySelectorAll(".mb-method").forEach(sel => sel.onchange = () => {
      const r = sel.closest("[data-mb-row]"), inp = r.querySelector(".mb-port"), p = parseInt(inp.value, 10) || 0;
      if (!p || p === 22 || p === 23) inp.value = sel.value === "ssh" ? 22 : 23;
      const ssh = sel.value === "ssh", key = ssh && r.querySelector(".mb-auth").value === "publickey";
      r.querySelectorAll("[data-mb-ssh]").forEach(el => { el.style.display = ssh ? "" : "none"; });
      r.querySelector("[data-mb-pw]").style.display = key ? "none" : "";
      r.querySelector("[data-mb-key]").style.display = key ? "" : "none";
      dirty();
    });
    host.querySelectorAll(".mb-key-pick").forEach(b => b.onclick = async () => {
      try {
        const p = await App().PickKeyFile();
        if (p) { b.closest("[data-mb-row]").querySelector(".mb-key").value = p; dirty(); }
      } catch (e) { toast(t("選択失敗") + ": " + terr(e), "err"); }
    });
    wirePasswordToggles(host);
    panel.querySelector("#mb-add").style.display = rows.length >= 5 ? "none" : "";
  };
  draw();
  panel.querySelector("#mb-add").onclick = () => {
    rows = collect();
    if (rows.length >= 5) return;
    rows.push({ method: "ssh", authMethod: "publickey" });
    dirty(); draw();
  };
  panel.querySelector("#mb-save").onclick = async () => {
    const chain = collect();
    try {
      await App().SaveMyBastions(chain);
      myLoginsDirty = false;
      // The settings panel above holds unsaved edits: this panel alone is
      // redrawn from what was saved.
      if (await settingsPanelSaved()) renderMyBastion();
      toast(chain.some(b => b.host) ? t("保存しました") : t("自分の踏み台の登録を消しました"), "ok");
    } catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); }
  };
}

// ---- OSタイプ tab ----

// All profiles live in the vault and are equally editable — the seeded 14
// defaults included. Deleting never touches the JSON files under
// export\os-profiles\, so ファイル読み込み can always restore a profile.
function renderOSTypes() {
  const root = document.getElementById("tab-ostypes");
  const profiles = INV.customProfiles || [];
  // Sort / filter (display only; see listView in app.js).
  const LV = "ostypes";
  const focus = listViewFocus();
  const visible = listViewApply(LV, profiles,
    p => [p.name, p.key, p.prompt],
    (p, k) => k === "login" ? (p.login || []).length : p[k]);
  renderListTab(root, `
    <div class="page-head">
      <div><div class="page-title">${esc(LANG === "ja" ? "OSタイプ一覧" : t("メニュー:OSタイプ"))}</div>
        <div class="page-sub">${esc(t("機器種別ごとのログイン自動化（待つ文字 → 送る文字）"))}${hintI(t("待つ文字は「#」「assword:」のような文字そのまま（部分一致）。標準プロファイルの JSON は export\\os-profiles\\ に自動で置かれ、アプリが消すことはないので、削除しても「読み込み」で戻せます。書き出しは「機器一覧」の一式書き出しに含まれます"))}</div></div>
      <div class="row-inline" style="gap:6px;white-space:nowrap">
        <button class="btn" id="prof-imp" data-tip="${esc(t("OSタイププロファイルの JSON を 1 ファイル読み込みます（削除した標準プロファイルの復元にも）"))}">${esc(t("読み込み"))}</button>
        <button class="btn primary" id="prof-add">${esc(t("＋ OSタイプを追加"))}</button>
      </div>
    </div>
    ${profiles.length ? listViewBar(LV, t("絞り込み（名前・プロンプト）")) : ""}
    <div class="panel scrollx">
      ${profiles.length === 0
        ? `<div class="empty">${esc(t("プロファイルがありません。「読み込み」で export\\os-profiles\\ のJSONから復元するか、「＋ OSタイプを追加」で作成してください。"))}</div>`
        : visible.length === 0 ? `<div class="empty">${esc(t("絞り込みに一致するプロファイルがありません"))}</div>`
        : `<table class="fixed" data-colw="ostypes"><thead><tr><th style="width:30px"></th>${listViewTh(LV, "name", t("名前"), "width:280px")}${listViewTh(LV, "prompt", t("プロンプト（完了の目印）"))}${listViewTh(LV, "login", t("ログイン手順"), "width:110px")}<th style="width:220px"></th></tr></thead><tbody id="prof-body">
        ${visible.map(p => `<tr data-key="${esc(p.key)}">
          ${listViewDragCell(LV)}
          <td><div class="clip" data-tip="${esc(p.name)}"><b>${esc(p.name)}</b></div></td>
          <td class="mono muted"><div class="clip" data-tip="${esc(p.prompt)}">${esc(p.prompt)}</div></td>
          <td class="muted">${esc(t("{n} 行", { n: (p.login || []).length }))}</td>
          <td class="ops"><div class="ops-btns">
            <button class="btn sm act-edit" data-pedit="${esc(p.key)}">${esc(t("編集"))}</button>
            <button class="btn sm act-copy" data-pcopy="${esc(p.key)}">${esc(t("複製"))}</button>
            <button class="btn sm act-del" data-pdel="${esc(p.key)}">${esc(t("削除"))}</button>
          </div></td></tr>`).join("")}</tbody></table>`}
    </div>`, [listView(LV)]);
  listViewWire(LV, root, renderOSTypes, focus);
  wireColResize(root);
  if (!listViewActive(LV)) wireRowReorder(root.querySelector("#prof-body"), async order => {
    try {
      await App().ReorderProfiles(order);
      INV = await App().GetInventory();
      PROFILES = await App().ListProfiles();
      renderOSTypes();
    } catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); }
  });
  root.querySelectorAll("[data-pedit]").forEach(b => b.onclick = () =>
    editProfile((INV.customProfiles || []).find(p => p.key === b.dataset.pedit)));
  root.querySelectorAll("[data-pcopy]").forEach(b => b.onclick = () => {
    // As a device's 複製: opened as a new, unsaved profile (…_copy) — none
    // exists until 保存.
    const src = (INV.customProfiles || []).find(p => p.key === b.dataset.pcopy);
    if (!src) return;
    const taken = new Set((INV.customProfiles || []).map(p => p.name.toLowerCase()));
    let nm = src.name + "_copy";
    for (let i = 2; taken.has(nm.toLowerCase()); i++) nm = `${src.name}_copy${i}`;
    editProfile(null, { ...JSON.parse(JSON.stringify(src)), key: "", name: nm });
    const inp = document.getElementById("p-name"); if (inp) { inp.focus(); inp.select(); }
  });
  root.querySelectorAll("[data-pdel]").forEach(b => b.onclick = async () => {
    const p = (INV.customProfiles || []).find(x => x.key === b.dataset.pdel);
    // A profile in use cannot go: said before the question rather than
    // after the user confirmed it (review 2026-11-23).
    const using = (INV.devices || []).filter(d => d.osType === b.dataset.pdel).map(d => d.name);
    if (using.length) {
      toast(t("機器 {n} 台がこの OS タイプを使用中のため削除できません（{d}）。機器の OS タイプを変えてから削除してください", { n: using.length, d: using.slice(0, 5).join(", ") + (using.length > 5 ? ", …" : "") }), "err");
      return;
    }
    if (!(await uiConfirm({ title: t("プロファイルを削除"), message: t("OSタイププロファイル「<b>{n}</b>」を削除しますか？<br><span class=\"muted\" style=\"font-size:12px\">標準プロファイルは export\\os-profiles\\ のJSONから、自作のものは一式書き出ししたフォルダから「読み込み」で戻せます</span>", { n: esc(p ? p.name : "") }), okLabel: t("削除"), danger: true }))) return;
    try {
      await App().DeleteProfile(b.dataset.pdel);
      INV = await App().GetInventory();
      PROFILES = await App().ListProfiles();
      renderOSTypes();
      toast(t("削除しました"), "ok");
    } catch (e) { toast(t("削除失敗") + ": " + terr(e), "err"); }
  });
  document.getElementById("prof-add").onclick = () => editProfile(null);
  document.getElementById("prof-imp").onclick = async () => {
    try {
      const res = await importOneFile(() => App().ImportOSProfileFile(), t("OSタイププロファイル"));
      if (res) {
        INV = await App().GetInventory();
        PROFILES = await App().ListProfiles();
        renderOSTypes();
        const done = res.same ? t("「{n}」は同じ内容で登録済みです", { n: res.name }) : t("「{n}」を読み込みました", { n: res.name });
        // Steps that type a change to the device go out on every run without
        // the change confirmation: named, shown for a minute (a click closes it; review 2026-12-10).
        if ((res.changeSteps || []).length) toast(done + " " + t("⚠ OSタイプの手順に、機器の設定を変更するコマンドを送る行があります。この行は実行のたびに確認なしで送られるので、内容を確認してください: {g}", { g: res.changeSteps.map(terr).join(" ／ ") }), "warn", { ms: 60000 });
        else toast(done, "ok");
      }
    } catch (e) { toast(t("読み込み失敗") + ": " + terr(e), "err"); }
  };
}

// Profile editor modal (defaults and user-made profiles are edited the same
// way).
// editProfile edits prof, or adds a new one (filled from tpl for 複製).
function editProfile(prof, tpl) {
    // 新規作成時は Cisco IOS 系の実例をすべて埋めた状態で開く（書き換えて使う）。
    // プロンプト・expectは「#」「Username:」等の文字そのまま（部分一致）。
    const p = prof || tpl || {
      name: "",
      prompt: "#",
      login: [
        { expect: "Username:", send: "{user}" },
        { expect: "Password:", send: "{password}" },
        { expect: ">", send: "enable" },
        { expect: "Password:", send: "{enable}" },
      ],
      pager: [{ send: "terminal length 0" }],
      disconnect: [{ send: "exit" }],
      answers: [{ expect: "[confirm]", enter: true }, { expect: "]?", enter: true }],
    };
    // Spread keeps fields the editor doesn't show (enter/sendRaw/delayMs on
    // imported built-ins) attached to their row so a save doesn't drop them.
    let steps = (p.login || []).map(s => ({ ...s, expect: s.expect || "", send: s.send || "" }));
    if (steps.length === 0) steps = [{ expect: "", send: "" }];
    const pagerCmd = (p.pager || []).map(s => s.send || "").filter(Boolean).join("\n");
    const discCmd = (p.disconnect || []).map(s => s.send || "").filter(Boolean).join("\n") || "exit";
    const node = h(`<div>
      <h3>${esc(prof ? t("OSタイププロファイルを編集") : t("OSタイププロファイルを追加"))}</h3>
      ${prof || tpl ? "" : `<p class="muted" style="font-size:13px;margin-top:-6px">${esc(t("Cisco IOS系の実例を入れてあります。機器に合わせて書き換えてください。"))}</p>`}
      <div class="grid-2">
        <div class="field"><label>${esc(t("プロファイル名"))} <span class="req">${esc(t("必須"))}</span></label><input id="p-name" value="${esc(p.name || "")}" placeholder="${esc(t("例: MyRouter OS"))}"></div>
        <div class="field"><label><span data-tip="${esc(t("コマンドが打てる状態のときに機器が出す表示（例: Router#）。コマンド送信後、これが再び現れたら「出力が終わった」と判定して次のコマンドを送ります。「#」のように末尾の記号だけ書いておけば、設定モードのプロンプト（例: FG(console)#）にも一致します"))}">${esc(t("プロンプト（コマンド完了の目印） ⓘ"))}</span> <span class="req">${esc(t("必須"))}</span></label><input id="p-prompt" class="mono" value="${esc(p.prompt || "")}"></div>
      </div>
      <div class="grid-2">
        <div class="field"><label><span data-tip="${esc(t("ログイン直後に流す、出力の一時停止（--More--）をなくすコマンド。OSによりコマンドやモードが違うため複数行OK（設定モードに入る手順ごと書けます）。FortiGateのように機器側で設定済みの場合は空欄でかまいません"))}">${esc(t("ページャ解除コマンド（任意・1行1コマンドで複数行可） ⓘ"))}</span></label>
          <textarea id="p-pager" class="mono" style="min-height:72px" placeholder="config system console&#10;set output standard&#10;end">${esc(pagerCmd)}</textarea></div>
        <div class="field"><label><span data-tip="${esc(t("出力の途中一時停止の表示。これが出たらスペースを送って続きを表示します。ページャ解除コマンドで止まらないOSだけ設定します"))}">${esc(t("ページャ表示の目印（任意） ⓘ"))}</span></label>
          <input id="p-more" class="mono" value="${esc(p.morePrompt || "")}" placeholder="--- more ---"></div>
      </div>
      <label style="font-size:12px;color:var(--text-dim)"><span data-tip="${esc(t("上から順に実行。expect列の表示が出るのを待ち、send列の文字列を入力。認証系の行（{user}/{password}/{enable}を送る行）は表示が出なければ自動でスキップされるため、SSH/Telnetで同じプロファイルが使えます。最後の行の入力が終わると自動で「プロンプト（コマンド完了の目印）」を待つため、目印を待つだけの行は不要です"))}">${esc(t("ログイン手順 ⓘ"))}</span></label>
      <div class="scroll"><table style="margin-top:6px">
        <thead><tr><th style="width:26px"></th><th style="width:36px">#</th><th><span data-tip="${esc(t("プロンプト・expectは待ちたい文字をそのまま書きます（例: Password:）。文字の一部が画面に現れた時点で一致します。大文字小文字は区別されます"))}">${esc(t("expect（待つ表示） ⓘ"))}</span></th><th><span data-tip="${esc(t("expectの表示が出たら入力する文字列。変数 {user} {password} {enable} は機器に登録した認証情報に置き換わります。認証系の行（{user}/{password}/{enable}を送る行）は、その表示が出ない機器・接続方式では自動でスキップされます（SSH直接続なら {user}/{password} の行は即スキップ）"))}">${esc(t("send（入力コマンド） ⓘ"))}</span></th><th style="width:76px"></th></tr></thead>
        <tbody id="p-rows"></tbody>
      </table></div>
      <button class="btn sm" id="p-addrow" type="button" style="margin-top:8px">${esc(t("＋ 行を追加"))}</button>
      <div class="muted" style="font-size:12px;margin-top:10px">${esc(t("send に使える変数（機器に登録した認証情報に置き換わります。クリックでコピー）:"))}</div>
      <table class="ph-table"><tbody>
        <tr><td class="mono">{user}</td><td>${esc(t("ログインユーザー名"))}</td></tr>
        <tr><td class="mono">{password}</td><td>${esc(t("ログインパスワード"))}</td></tr>
        <tr><td class="mono">{enable}</td><td>${esc(t("enable / 昇格パスワード"))}</td></tr>
      </tbody></table>
      <div class="field" style="max-width:300px;margin-top:12px"><label><span data-tip="${esc(t("実行終了時にログアウトのため送るコマンド。上から順に1行ずつ送信します（例: exitを2回でログアウトする機器は2行書く）"))}">${esc(t("切断コマンド（1行1コマンドで複数行可） ⓘ"))}</span></label>
        <textarea id="p-disc" class="mono" style="min-height:60px" placeholder="exit&#10;exit">${esc(discCmd)}</textarea></div>
      <label style="font-size:12px;color:var(--text-dim);display:block;margin-top:12px"><span data-tip="${esc(t("一括実行でコマンドが確認を求めてきたとき（例: copy run start の「Destination filename [startup-config]?」、clear counters の「[confirm]」）に自動で返す答え。出力の末尾がこの表示になったら、右の文字を送ります（空欄なら Enter＝機器の既定値で進む）。設定しないと、そのコマンドはタイムアウトまで待って失敗します。{user} {password} などの変数は使えません（想定外の質問へパスワードを送らないため）。既定値の無い質問（「[]?」）には Enter を返しません"))}">${esc(t("確認への自動応答（任意） ⓘ"))}</span></label>
      <div class="scroll"><table style="margin-top:6px">
        <thead><tr><th>${esc(t("待つ表示（質問の末尾）"))}</th><th>${esc(t("送る文字（空欄 = Enter）"))}</th><th style="width:44px"></th></tr></thead>
        <tbody id="p-ans"></tbody>
      </table></div>
      <button class="btn sm" id="p-addans" type="button" style="margin-top:8px">${esc(t("＋ 行を追加"))}</button>
      <div class="modal-actions">
        <button class="btn" id="p-cancel">${esc(t("キャンセル"))}</button>
        <button class="btn" id="p-save-test" data-tip="${esc(t("保存してから実行タブへ移り、この OS タイプの機器を絞り込みます。「⚡ 接続確認のみ」でログインまで試せます"))}">${esc(t("保存して接続確認へ"))}</button>
        <button class="btn primary" id="p-save" data-tip="Ctrl+Enter">${esc(t("保存"))}</button>
      </div>
    </div>`);
    openModal(node);
    wireCopyCells(node);
    const tbody = node.querySelector("#p-rows");
    function collect() {
      // Rows are read in DOM order (so a drag-reorder sticks); each row's
      // data-idx points back into `steps` so hidden fields the editor doesn't
      // show (enter/sendRaw/delayMs on imported profiles) survive edits.
      const arr = [];
      tbody.querySelectorAll("tr").forEach(r => arr.push({
        ...(steps[parseInt(r.dataset.idx, 10)] || {}),
        expect: r.querySelector(".p-exp").value,
        send: r.querySelector(".p-snd").value,
      }));
      return arr;
    }
    function render() {
      tbody.innerHTML = steps.map((s, i) => `
        <tr data-key="${i}" data-idx="${i}">
          <td class="drag-handle" data-tip="${dragHandleTip()}">⠿</td>
          <td class="muted">${i + 1}</td>
          <td><input class="p-exp mono" style="width:100%" value="${esc(s.expect)}"></td>
          <td><input class="p-snd mono" style="width:100%" value="${esc(s.send)}" placeholder="${esc(s.enter ? t("（Enter だけ送る）") : s.sendRaw ? t("（制御文字を送る: {r}）", { r: JSON.stringify(s.sendRaw) }) : "")}"></td>
          <td style="white-space:nowrap">
            <button class="btn sm" type="button" data-ins="${i}" data-tip="${esc(t("この行の下に挿入"))}">＋</button>
            <button class="btn sm act-del" type="button" data-rm="${i}" data-tip="${esc(t("この行を削除"))}">×</button>
          </td>
        </tr>`).join("");
      tbody.querySelectorAll("[data-rm]").forEach(btn => btn.onclick = () => {
        steps = collect(); steps.splice(parseInt(btn.dataset.rm, 10), 1);
        if (steps.length === 0) steps = [{ expect: "", send: "" }];
        render();
      });
      tbody.querySelectorAll("[data-ins]").forEach(btn => btn.onclick = () => {
        const i = parseInt(btn.dataset.ins, 10);
        steps = collect(); steps.splice(i + 1, 0, { expect: "", send: "" });
        render();
      });
      // Drag-reorder rows; collect() reads the new DOM order.
      wireRowReorder(tbody, () => { steps = collect(); render(); });
    }
    render();
    node.querySelector("#p-addrow").onclick = () => { steps = collect(); steps.push({ expect: "", send: "" }); render(); };
    // 確認への自動応答: expect → send (empty = Enter).
    let answers = (p.answers || []).map(a => ({ ...a, expect: a.expect || "", send: a.send || "" }));
    const ansBody = node.querySelector("#p-ans");
    const collectAns = () => [...ansBody.querySelectorAll("tr[data-idx]")].map(r => ({
      ...(answers[parseInt(r.dataset.idx, 10)] || {}),
      expect: r.querySelector(".a-exp").value, send: r.querySelector(".a-snd").value,
    }));
    function renderAns() {
      ansBody.innerHTML = answers.map((a, i) => `
        <tr data-idx="${i}">
          <td><input class="a-exp mono" style="width:100%" value="${esc(a.expect)}" placeholder="[confirm]"></td>
          <td><input class="a-snd mono" style="width:100%" value="${esc(a.send)}" placeholder="${esc(t("（Enter）"))}"></td>
          <td><button class="btn sm act-del" type="button" data-arm="${i}" data-tip="${esc(t("この行を削除"))}">×</button></td>
        </tr>`).join("") || `<tr><td colspan="3" class="muted" style="font-size:12px">${esc(t("（なし）"))}</td></tr>`;
      ansBody.querySelectorAll("[data-arm]").forEach(b => b.onclick = () => {
        answers = collectAns(); answers.splice(parseInt(b.dataset.arm, 10), 1); renderAns();
      });
    }
    renderAns();
    node.querySelector("#p-addans").onclick = () => { answers = collectAns(); answers.push({ expect: "", send: "" }); renderAns(); };
    guardDiscard(node, "#p-cancel");
    // 保存して接続確認へ: the run tab, filtered to this OS type's devices,
    // where ⚡ 接続確認のみ tries the login — a profile for a new vendor
    // used to mean saving, finding a device, switching tabs, filtering.
    node.querySelector("#p-save-test").onclick = async () => {
      if (profSaving) return;
      const saved = await saveProfile();
      if (!saved) return;
      const devs = (INV.devices || []).filter(d => d.osType === saved.key && !d.cliOff);
      if (!devs.length) { toast(t("この OS タイプの機器がまだありません。機器の編集で OS タイプに「{n}」を選んでから、実行タブの「⚡ 接続確認のみ」で試せます", { n: saved.name }), "warn"); return; }
      // A batch going on the run tab is left alone (its group, its rows).
      if (running) { toast(t("一括実行中のため実行タブは切り替えません。終了後に実行タブの「⚡ 接続確認のみ」で試せます"), "warn"); return; }
      if (!runGroupSel || !devs.some(d => (d.group || "") === (runGroupSel === RUN_UNGROUPED ? "" : runGroupSel))) {
        // As the run tab's own group selector: the previous group's results
        // (and ↻) are asked about before they go.
        if (!(await runSwitchGroup(devs[0].group || RUN_UNGROUPED, false))) { toast(t("前回の実行結果を残したため、実行タブのグループは切り替えませんでした"), "warn"); return; }
      }
      runFilter.text = saved.name; runFilter.site = ""; runFilter.status = "";
      await switchTab("run");
      toast(t("OS タイプ「{n}」の機器に絞り込みました。「⚡ 接続確認のみ」でログインまで試せます", { n: saved.name }), "ok");
    };
    // saveProfile writes the editor's profile; the saved profile (key and
    // name) comes back, or null when the save failed.
    // One save at a time: a double click saved once and then reported the
    // second call's 同名のプロファイル refusal as 保存失敗 (review 2026-11-23).
    let profSaving = false;
    async function saveProfile() {
      if (profSaving) return null;
      const login = collect().filter(s => s.expect.trim() || s.send.trim() || s.enter || s.sendRaw)
        .map(s => ({ ...s, expect: s.expect.trim(), send: s.send.trim() }));
      const pagerLines = node.querySelector("#p-pager").value
        .split("\n").map(l => l.trim()).filter(Boolean);
      const discLines = node.querySelector("#p-disc").value
        .split("\n").map(l => l.trim()).filter(Boolean);
      const out = {
        key: p.key || "",
        name: node.querySelector("#p-name").value.trim(),
        prompt: node.querySelector("#p-prompt").value.trim(),
        morePrompt: node.querySelector("#p-more").value.trim(),
        login,
        // As disconnect below: a line whose send is still there keeps its
        // expect / delayMs (a hand-written JSON's; review 2026-12-10).
        pager: (pagerLines.join("\n") === pagerCmd && (p.pager || []).length)
          ? p.pager
          : pagerLines.map(l => { const o = (p.pager || []).find(st => (st.send || "") === l); return o ? { ...o } : { send: l }; }),
        // The textarea only shows the send of each disconnect step: a step
        // whose send is still there keeps its expect (an edit of one line
        // used to drop the expects of all of them).
        disconnect: (discLines.join("\n") === discCmd && (p.disconnect || []).length)
          ? p.disconnect
          : discLines.map(l => { const o = (p.disconnect || []).find(st => (st.send || "") === l); return o ? { ...o } : { send: l }; }),
        answers: collectAns().filter(a => a.expect.trim())
          .map(a => ({ ...a, expect: a.expect.trim(), send: a.send.trim(), enter: !a.send.trim() && !a.sendRaw })),
      };
      profSaving = true;
      const btns = [node.querySelector("#p-save"), node.querySelector("#p-save-test")];
      btns.forEach(b => { if (b) b.disabled = true; });
      try {
        await App().SaveProfile(out);
        INV = await App().GetInventory();
        PROFILES = await App().ListProfiles();
        closeModal();
        renderOSTypes();
        toast(t("保存しました"), "ok");
        return PROFILES.find(x => (out.key && x.key === out.key) || x.name === out.name) || { key: out.key, name: out.name };
      } catch (e) { toast(t("保存失敗") + ": " + terr(e), "err"); return null; }
      finally { profSaving = false; btns.forEach(b => { if (b) b.disabled = false; }); }
    }
    node.querySelector("#p-save").onclick = saveProfile;
}

// importOneFile reads one command-set / OS-profile file (read: the backend
// call with its file dialog). When a set / profile of that name is already
// there and differs, nothing has changed yet: ask whether to replace it, add
// the file under another name, or stop. Returns the FileImport, or null when
// nothing was read.
async function importOneFile(read, what) {
  let res = await read();
  // A command set file with lines whose last numbers may be pauses or part
  // of the command: asked line by line first (2nd final review 2026-12-04
  // A-2). Only such a file asks; any other imports as it always did.
  if (res && res.ambiguous && res.ambiguous.length) {
    const pause = await askAmbiguousLines(res.name, res.ambiguous);
    res = pause ? await App().ResolveCommandSetLines(pause) : await App().ResolveFileImport("cancel");
  }
  if (!res || (!res.imported && !res.conflict)) return null; // dialog cancelled
  if (res.conflict) {
    const c = await uiChoice({
      title: t("同じ名前があります"),
      message: t("{what}「<b>{n}</b>」は既にあります。読み込んだファイルの内容で置き換えますか？", { what: esc(what), n: esc(res.conflict) }) +
        `<br><span class="muted" style="font-size:12px">${esc(t("置き換えると、今の内容は戻せません（使っている機器はそのまま置き換えた内容を使います）"))}</span>`,
      buttons: [{ id: "cancel", label: t("やめる") }, { id: "rename", label: t("別名で追加（{n}）", { n: res.altName }) }, { id: "replace", label: t("置き換える"), cls: "danger" }],
    });
    res = await App().ResolveFileImport(c === "replace" || c === "rename" ? c : "cancel");
    if (!res || !res.imported) return null;
  }
  return res;
}

// askAmbiguousLines: for each line, its numbers as the pauses or as part of
// the command (the default the backend gives: pauses in a file PalaTerm
// wrote, part of the command in one written by hand). The line numbers to
// read as pauses, or null for やめる.
function askAmbiguousLines(name, lines) {
  return new Promise(resolve => {
    const rows = lines.map((l, i) => `<div style="border-top:1px solid var(--border);padding:8px 0">
      <div class="muted" style="font-size:12px">${esc(t("{n} 行目", { n: l.line }))}</div>
      <label style="display:block;margin:4px 0"><input type="radio" name="amb${i}" value="text"${l.default ? "" : " checked"}>
        ${esc(t("コマンドの一部"))}: <code>${esc(l.asText)}</code> <span class="muted" style="font-size:12px">${esc(t("（待機 1 秒・1 秒）"))}</span></label>
      <label style="display:block;margin:4px 0"><input type="radio" name="amb${i}" value="pause"${l.default ? " checked" : ""}>
        ${esc(t("待機秒"))}: <code>${esc(l.asPause)}</code> <span class="muted" style="font-size:12px">${esc(t("（待機 {a} 秒・{b} 秒）", { a: l.pauseSec, b: l.serialSec }))}</span></label>
    </div>`).join("");
    const node = h(`<div>
      <h3>${esc(t("数字で終わる行の読み方"))}</h3>
      <p style="font-size:13px;margin-top:-6px">${esc(t("「{n}」の次の行は、末尾の 2 つの数字が待機秒なのかコマンドの一部なのか決められません。行ごとに選んでください。", { n: name }))}
        ${hintI(t("ファイルの中で「# palaterm: cmd=コマンド,待機秒,待機秒」と書いた行は、末尾の 2 つの数字を必ず待機秒として読みます（この確認は出ません）。"))}</p>
      <div style="max-height:50vh;overflow:auto">${rows}</div>
      <div class="modal-actions">
        <button class="btn" id="amb-cancel">${esc(t("やめる"))}</button>
        <button class="btn primary" id="amb-ok">${esc(t("この読み方で読み込む"))}</button>
      </div>
    </div>`);
    openModal(node, "mid");
    node.querySelector("#amb-cancel").onclick = () => { closeModal(); resolve(null); };
    node.querySelector("#amb-ok").onclick = () => {
      const pause = lines.filter((l, i) => (node.querySelector(`input[name="amb${i}"]:checked`) || {}).value === "pause").map(l => l.line);
      closeModal(); resolve(pause);
    };
  });
}

// unlockRecover is the lock screen's answer to a failed unlock (app.js
// doUnlock): when the vault is damaged but its previous generation opens with
// this password, offer to restore it. True when the vault is open now.
async function unlockRecover(pw) {
  const info = await App().GetUnlockInfo().catch(() => null);
  if (!info || !info.backupAt) return false;
  // The vault file gone, its .bak still there (review 2026-12-04 S-3): not
  // a damaged file, and nothing is kept aside.
  const gone = !(await App().VaultExists().catch(() => true));
  const ok = await uiConfirm({
    title: t("保管庫を復元"),
    message: gone
      ? t("保管庫のファイル（data\\palaterm_vault.enc）が見つかりません。<br>1 世代前の控え（{at} に保存）はこのパスワードで開けます。控えから復元しますか？", { at: esc(info.backupAt) })
      : t("保管庫のファイル（data\\palaterm_vault.enc）をこのパスワードで開けませんでした。ファイルが壊れている可能性があります。<br>1 世代前の控え（{at} に保存）はこのパスワードで開けます。控えから復元しますか？", { at: esc(info.backupAt) }) +
      `<br><span class="muted" style="font-size:12px">${esc(t("今のファイルは消さずに palaterm_vault.enc.broken-日時 という名前で残します。控えのあとに行った変更は戻りません。"))}</span>`,
    okLabel: t("1 世代前から復元"),
  });
  if (!ok) return false;
  try {
    const kept = await App().RestoreVaultBackup(pw);
    toast(kept ? t("1 世代前の控えから復元しました（壊れていたファイルは data\\{f} として残しました）", { f: kept }) : t("1 世代前の控えから復元しました"), "ok");
    return true;
  } catch (e) { toast(t("復元できません") + ": " + terr(e), "err"); return false; }
}

// unlockNotices tells, right after an unlock, what the backend found: a
// vault saved by a newer PalaTerm (opened read-only, unless the user chooses
// to edit it here anyway), profiles that were given new keys.
async function unlockNotices() {
  const info = await App().GetUnlockInfo().catch(() => null);
  if (!info) return;
  if (info.rekeyed && info.rekeyed.length) {
    toast(t("同じ内部キーを持つOSタイププロファイルを分けました: {list}（機器は先にあったプロファイルのままです。こちらを使う機器があれば選び直してください）", { list: info.rekeyed.join(", ") }), "warn");
  }
  if (info.newer && info.readOnly) {
    const c = await uiChoice({
      title: t("新しい版で保存された保管庫です"),
      message: esc(t("この保管庫は新しい版の PalaTerm{v} で保存されています。この版で保存すると、新しい版で追加された設定が消えます。", { v: info.savedBy ? " (v" + info.savedBy + ")" : "" })) +
        "<br>" + esc(t("新しい版の PalaTerm を使うことをお勧めします。この版では読み取り専用で開きます。")),
      buttons: [{ id: "edit", label: t("この版で編集する（新しい版の設定は消えます）"), cls: "danger" }, { id: "ro", label: t("読み取り専用で開く"), cls: "primary", esc: true }],
    });
    if (c === "edit") {
      try { await App().AllowOlderSave(); toast(t("この版で保存できるようにしました"), "warn"); }
      catch (e) { toast(t("この版で保存できるようにできませんでした（読み取り専用のままです）") + ": " + terr(e), "err"); }
    }
    else toast(t("読み取り専用で開いています（変更は保存されません）"), "warn");
  }
}

wireEvents();
