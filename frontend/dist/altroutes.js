// 予備の経路 (model.Device.AltRoutes) in the device's editor: other ways
// into the same device — another address of it and the jump hosts in front
// of that — tried in their order when the usual route is down, or chosen
// for one terminal or one run.
//
// altRoutesEditor draws them into host (a card per route, 追加 by addBtn)
// and returns { collect() }: the routes as they are to be saved. What the
// form does not show of a hop (SSH key, old ciphers) is kept as it was.
//
// usualMine() tells whether the usual route is set to go through the own
// jump hosts now (the form's checkbox).
//
// dev is the saved device being edited (null for a new one): a hop that is
// saved with it gets この踏み台のホストキーを忘れる (ClearRouteHopHostKeys).
function altRoutesEditor(host, addBtn, initial, dev, usualMine) {
  // _at: where the route / the hop is in the saved device (the key is
  // forgotten there), _mine: whether the saved route goes through the own
  // jump hosts. Routes and hops added in the form have none.
  let routes = (initial || []).map((r, i) => ({ ...r, _at: i, _mine: !!r.useMyBastion, bastions: (r.bastions || []).map((b, j) => ({ ...b, _at: j, _host: b.host })) }));
  const MAX_HOPS = 5;
  function sync() {
    host.querySelectorAll("[data-route]").forEach((card, i) => {
      const r = routes[i];
      if (!r) return;
      r.name = card.querySelector(".ar-name").value.trim();
      r.host = card.querySelector(".ar-host").value.trim();
      r.conn = card.querySelector(".ar-conn").value;
      r.port = parseInt(card.querySelector(".ar-port").value, 10) || 0;
      r.useMyBastion = card.querySelector(".ar-mine").checked;
      card.querySelectorAll("[data-route-hop]").forEach((row, j) => {
        const b = r.bastions[j];
        if (!b) return;
        b.host = row.querySelector(".ar-bhost").value.trim();
        b.method = row.querySelector(".ar-bmethod").value;
        b.port = parseInt(row.querySelector(".ar-bport").value, 10) || 0;
        b.username = row.querySelector(".ar-buser").value;
        b.password = row.querySelector(".ar-bpw").value;
        b.jumpCommand = row.querySelector(".ar-bjump").value;
      });
    });
  }
  function hopHTML(b, j, mine) {
    return `<div data-route-hop style="border-top:1px solid var(--border);padding-top:8px;margin-top:8px">
      <div class="row-inline" style="justify-content:space-between;margin-bottom:6px">
        <span>${esc(mine ? t("{n}段目の踏み台（自分の踏み台の後）", { n: j + 1 }) : t("{n}段目の踏み台", { n: j + 1 }))}</span>
        <span class="row-inline" style="gap:6px">
          ${dev && dev.id && b._at != null && b._host ? `<button class="btn sm warn-outline" type="button" data-ar-forget="${j}" data-tip="${esc(t("この踏み台のホストキーの記録を消します。踏み台を交換した（鍵が変わった）ときだけ。次の接続で新しい鍵を記録します"))}">${esc(t("この踏み台のホストキーを忘れる（交換したとき）"))}</button>` : ""}
          <button class="btn sm act-del" type="button" data-ar-rmhop="${j}">${esc(t("削除"))}</button>
        </span>
      </div>
      <div class="grid-3">
        <div class="field" style="margin-bottom:8px"><label>${esc(t("ホスト"))} <span class="req">${esc(t("必須"))}</span></label><input class="ar-bhost" value="${esc(b.host || "")}"></div>
        <div class="field" style="margin-bottom:8px"><label>${esc(t("接続方式"))}</label><select class="ar-bmethod">
          <option value="ssh" ${b.method !== "telnet" ? "selected" : ""}>SSH</option>
          <option value="telnet" ${b.method === "telnet" ? "selected" : ""}>Telnet</option></select></div>
        <div class="field" style="margin-bottom:8px"><label>${esc(t("ポート"))}</label><input class="ar-bport" type="number" value="${esc(b.port ? String(b.port) : "")}" placeholder="${esc(t("既定"))}"></div>
      </div>
      <div class="grid-3">
        <div class="field" style="margin-bottom:8px"><label>${esc(t("ユーザー"))}</label><input class="ar-buser" value="${esc(b.username || "")}"></div>
        <div class="field" style="margin-bottom:8px"><label>${esc(t("パスワード"))}</label><input class="ar-bpw" type="password" value="${esc(b.password || "")}"></div>
        <div class="field" style="margin-bottom:8px"><label>${esc(t("ジャンプコマンド"))}${hintI(t("この踏み台から次へ進むときに打つコマンド。空欄なら標準（ssh / telnet）。ルーターの踏み台などコマンドの形が違うときに指定します。例: telnet {host} {port}"))}</label><input class="ar-bjump mono" value="${esc(b.jumpCommand || "")}" placeholder="telnet {host}"></div>
      </div>
    </div>`;
  }
  function render() {
    host.innerHTML = routes.map((r, i) => `
      <div class="card" data-route style="padding:14px 16px;margin:10px 0">
        <div class="row-inline" style="justify-content:space-between;margin-bottom:8px">
          <b>${esc(t("予備の経路 {n}", { n: i + 1 }))}</b>
          <button class="btn sm act-del" type="button" data-ar-rm="${i}">${esc(t("削除"))}</button>
        </div>
        <div class="grid-2">
          <div class="field" style="margin-bottom:8px"><label>${esc(t("経路の名前（任意）"))}</label><input class="ar-name" value="${esc(r.name || "")}" placeholder="${esc(t("例: LAN 側"))}"></div>
          <div class="field" style="margin-bottom:8px"><label>${esc(t("IPアドレス"))} <span class="req">${esc(t("必須"))}</span></label><input class="ar-host" value="${esc(r.host || "")}"></div>
        </div>
        <div class="grid-2">
          <div class="field" style="margin-bottom:8px"><label>${esc(t("接続方式"))}</label><select class="ar-conn">
            <option value="" ${!r.conn ? "selected" : ""}>${esc(t("通常の経路と同じ"))}</option>
            <option value="ssh" ${r.conn === "ssh" ? "selected" : ""}>SSH</option>
            <option value="telnet" ${r.conn === "telnet" ? "selected" : ""}>Telnet</option></select></div>
          <div class="field" style="margin-bottom:8px"><label>${esc(t("ポート"))}</label><input class="ar-port" type="number" value="${esc(r.port ? String(r.port) : "")}" placeholder="${esc(t("既定"))}"></div>
        </div>
        <div class="field" style="margin-bottom:4px"><label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-weight:normal">
          <input type="checkbox" class="ar-mine" ${r.useMyBastion ? "checked" : ""} style="width:auto">${esc(t("この経路でも自分の踏み台を先に通る"))}</label></div>
        ${(r.bastions || []).map((b, j) => hopHTML(b, j, r.useMyBastion)).join("")}
        ${(r.bastions || []).length >= MAX_HOPS ? "" : `<button class="btn sm" type="button" data-ar-addhop="${i}" style="margin-top:8px">${esc(t("＋ 踏み台を追加"))}</button>`}
      </div>`).join("");
    host.querySelectorAll("[data-ar-rm]").forEach(btn => btn.onclick = () => { sync(); routes.splice(parseInt(btn.dataset.arRm, 10), 1); render(); });
    host.querySelectorAll("[data-ar-addhop]").forEach(btn => btn.onclick = () => {
      sync();
      const r = routes[parseInt(btn.dataset.arAddhop, 10)];
      r.bastions = r.bastions || [];
      if (r.bastions.length < MAX_HOPS) r.bastions.push({ method: "ssh", authMethod: "password" });
      render();
      const rows = host.querySelectorAll("[data-route]")[routes.indexOf(r)].querySelectorAll("[data-route-hop]");
      rows[rows.length - 1].querySelector(".ar-bhost").focus();
    });
    host.querySelectorAll("[data-route]").forEach((card, i) => {
      card.querySelectorAll("[data-ar-rmhop]").forEach(btn => btn.onclick = () => { sync(); routes[i].bastions.splice(parseInt(btn.dataset.arRmhop, 10), 1); render(); });
      card.querySelector(".ar-mine").onchange = () => { sync(); render(); };
      card.querySelectorAll("[data-ar-forget]").forEach(btn => btn.onclick = async () => {
        const r = routes[i], b = r.bastions[parseInt(btn.dataset.arForget, 10)];
        if (typeof App().ClearRouteHopHostKeys !== "function") { toast(t("この版では踏み台のホストキーを忘れる操作がありません"), "err"); return; }
        const ok = await subConfirm(esc(t("機器「{n}」の予備の経路 {r} の踏み台（{h}）のホストキーの記録を消します。次の接続で新しい鍵を記録します。踏み台を交換した／OS を再インストールした場合だけ続けてください。心当たりがなければ、なりすましの可能性があるため続けずネットワーク管理者に確認してください。", { n: dev.name, r: r._at + 1, h: b._host })), t("踏み台を交換したので忘れる"), t("キャンセル"));
        if (!ok) return;
        // The saved chain as connected: the own jump hosts first when the
        // saved route goes through them.
        // (None registered: the chain still has one own hop in front.)
        const own = r._mine ? Math.max(1, (INV.myBastions || []).filter(x => x.host).length) : 0;
        try { await App().ClearRouteHopHostKeys(dev.id, r._at + 1, own + b._at); toast(t("踏み台のホストキーを忘れました。次の接続で新しい鍵を記録します"), "ok"); }
        catch (e) { toast(terr(e), "err"); }
      });
    });
    wirePasswordToggles(host);
  }
  addBtn.onclick = () => {
    sync();
    // A new route starts through the own jump hosts when the usual route
    // goes through them now: what is behind them is seldom reached without.
    routes.push({ bastions: [], useMyBastion: !!(usualMine && usualMine()) });
    render();
    const cards = host.querySelectorAll("[data-route]");
    cards[cards.length - 1].querySelector(".ar-host").focus();
  };
  render();
  return {
    // The routes to save: hops without a host are left out, as the
    // device's own are.
    collect() {
      sync();
      return routes.map(r => {
        const o = { ...r, bastions: (r.bastions || []).filter(b => b.host).map(b => { const c = { ...b }; delete c._at; delete c._host; return c; }) };
        delete o._at; delete o._mine;
        if (!o.bastions.length) delete o.bastions;
        return o;
      });
    },
    // focus puts the caret on route n's address (1-based), for an error
    // the save came back with.
    focus(n) {
      const card = host.querySelectorAll("[data-route]")[n - 1];
      if (card) { card.scrollIntoView({ block: "center" }); card.querySelector(".ar-host").focus(); }
    },
  };
}
