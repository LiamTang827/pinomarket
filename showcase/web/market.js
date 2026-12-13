"use strict";

const byId = (id) => document.getElementById(id);
const publicSite = document.querySelector('meta[name="pinomarket-mode"]')?.content === "archive";
const ledgerKey = "pinomarket.paper-account.v1";
const savedKey = "pinomarket.watchlist.v1";
const initialAccount = {cash: 100000, trades: []};
const number = new Intl.NumberFormat("en-US", {minimumFractionDigits: 2, maximumFractionDigits: 2});
const points = (cents) => number.format(cents / 100);
const quote = (market, side) => side === "yes" ? market.yes : 100 - market.yes;
const outcomeName = (side) => side === "yes" ? "是" : "否";
const actionName = (action) => action === "buy" ? "买入" : "卖出";
const ticket = byId("ticket");
let markets = [];
let account = initialAccount;
let saved = new Set();
let category = "全部";
let savedOnly = false;
let order = null;
let processing = false;
let pendingRequest = null;
let memoryOnly = false;

const paths = {
  search: "M20 20l-5-5M17 10a7 7 0 1 1-14 0a7 7 0 1 1 14 0",
  wallet: "M20 8V6a2 2 0 0 0-2-2H5a2 2 0 0 0 0 4h15v12H5a2 2 0 0 1-2-2V6M21 12h-5a2 2 0 0 0 0 4h5z",
  bookmark: "M5 5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v16l-7-4.5L5 21z",
  trend: "M2 17l7-7 4 4 9-10M15 4h7v7",
  sort: "M7 4v16m-4-4 4 4 4-4m6 4V4m-4 4 4-4 4 4",
  down: "M6 9l6 6 6-6",
  right: "M4 12h16m-6-6 6 6-6 6",
  nodes: "M15 5a3 3 0 1 1-6 0 3 3 0 0 1 6 0M7 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0M23 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0M5.5 15.3l5-7.7m3 0 5 7.7M7 18h10",
  shield: "M12 2 4 5v6c0 5 3 9 8 11 5-2 8-6 8-11V5zM8 12l3 3 5-6",
  close: "M6 6l12 12M6 18 18 6",
  check: "M5 12l5 5L20 7",
  time: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2",
  all: "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  sport: "M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0M5.4 5.3l13.2 13.4M5.4 18.7 18.6 5.3M3 11a10 10 0 0 1 10 10M11 3a10 10 0 0 0 10 10",
  crypto: "M21.5 12a9.5 9.5 0 1 1-19 0a9.5 9.5 0 0 1 19 0M8 8h5.5a2 2 0 0 1 0 4H9.5h4.6a2 2 0 0 1 0 4H8m2-8v8m1-10v2m2-2v2m-2 8v2m2-2v2",
  tech: "M5 5h14v14H5zM9 9h6v6H9zM9 2v3m6-3v3M2 9h3m-3 6h3m14-6h3m-3 6h3M9 19v3m6-3v3",
  space: "M8 16a6 6 0 1 1 8-8 6 6 0 1 1-8 8M8 8C-4 18 0 23 14 14S24 3 18 5",
  music: "M9 17V5l12-2v12M9 17a3.5 3 0 1 1-7 0 3.5 3 0 1 1 7 0M21 15a3.5 3 0 1 1-7 0 3.5 3 0 1 1 7 0",
  pulse: "M1 12h5l3-8 5 16 3-8h6",
  bars: "M5 20V12M12 20V4M19 20V8",
  spark: "M3 12c6 0 9-3 9-9 0 6 3 9 9 9-6 0-9 3-9 9 0-6-3-9-9-9",
};
function icon(name) {
  return `<svg class="ico" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${paths[name]}"/></svg>`;
}
document.querySelectorAll("[data-icon]").forEach(el => el.innerHTML = icon(el.dataset.icon));

function priceHistory(market) {
  // The fictional 24-hour series ends at the fixed paper quote.
  let seed = (market.tile + 4) * 12347;
  const start = market.yes - market.change;
  let offset = 0;
  return Array.from({length: 65}, (_, i) => {
    seed = (seed * 16807) % 2147483647;
    offset = offset * .79 + ((seed / 2147483647) - .5) * 3.4;
    const movement = Math.sin(Math.PI * i / 64) * offset;
    return start + market.change * i / 64 + movement;
  });
}
function lineChart(market, big = false) {
  const data = priceHistory(market);
  const low = Math.min(...data);
  const high = Math.max(...data);
  const height = big ? 150 : 38;
  const width = big ? 360 : 124;
  const xy = data.map((v, index) => [
    (width - 8) * index / (data.length - 1) + 4,
    5 + (height - 10) * (high - v) / (high - low),
  ]);
  const path = xy.map(([x,y], i) => (i ? "L" : "M") + x.toFixed(1) + " " + y.toFixed(1)).join(" ");
  const [endX,endY] = xy[xy.length - 1];
  const color = market.change > 0 ? "#079c72" : "#ed5769";
  return `<svg class="sparkline" viewBox="0 0 ${width} ${height}" preserveAspectRatio="none" aria-hidden="true">
    <path d="${path} V${height} H4 Z" fill="${color}" opacity=".065"/>
    <path d="${path}" fill="none" stroke="${color}" stroke-width="${big ? 2.2 : 1.65}" stroke-linejoin="round" vector-effect="non-scaling-stroke"/>
    <circle cx="${endX}" cy="${endY}" r="${big ? 3.5 : 2.5}" fill="${color}"/>
  </svg>`;
}
function thumbnail(market) {
  if (market.tile < 0) return '<span class="thumb football"></span>';
  const tileX = market.tile % 3 * 50;
  const tileY = Math.floor(market.tile / 3) * 50;
  return `<span class="thumb" style="background-position:${tileX}% ${tileY}%"></span>`;
}
function delta(market) {
  return `<span class="delta ${market.change > 0 ? "up" : "fall"}" title="24 小时模拟概率变动">${market.change > 0 ? "↗" : "↘"} ${Math.abs(market.change)} 个百分点</span>`;
}
function volume(market) {
  return (market.volume / 10000).toFixed(1) + " 万";
}
function sides(market) {
  return `<div class="sides">
    <button class="yes" data-open="${market.id}" data-choice="yes">是 <b>${points(market.yes)}</b></button>
    <button class="no" data-open="${market.id}" data-choice="no">否 <b>${points(100-market.yes)}</b></button>
  </div>`;
}
function renderSpotlight() {
  const market = markets[0];
  const starred = saved.has(market.id);
  byId("spotlight").innerHTML = `<div class="hero-content">
    <div class="spot-kicker">${icon("spark")} 焦点市场 <i></i> 足球</div>
    <h2><button data-open="${market.id}">巴西能夺得 2030 年<br>世界杯冠军吗？</button></h2>
    <div class="hero-price"><strong>${market.yes}%</strong> 夺冠概率 ${delta(market)}</div>
    ${sides(market)}
    ${orderingStrip(market)}
  </div>
  <button data-save="${market.id}" class="icon-button save hero-save" aria-label="${starred ? "取消收藏" : "收藏"}${market.title}" aria-pressed="${starred}">${icon("bookmark")}</button>`;
  byId("leaders").innerHTML = [...markets].sort((a,b) => Math.abs(b.change) - Math.abs(a.change))
    .slice(0, 4).map(m => `<button class="mover" data-open="${m.id}">
      ${thumbnail(m)}<span class="mini-title">${m.short}</span>
      <span class="mover-quote"><b>${m.yes}%</b>${delta(m)}</span>
    </button>`).join("");
}
function card(m) {
  const starred = saved.has(m.id);
  return `<article class="card surface">
    <div class="card-head">${thumbnail(m)}
      <div class="card-info"><span>${m.category}</span><h2><button data-open="${m.id}">${m.title}</button></h2></div>
      <button class="icon-button save" data-save="${m.id}" aria-pressed="${starred}" aria-label="${starred ? "取消收藏" : "收藏"}${m.title}">${icon("bookmark")}</button>
    </div>
    <div class="card-stats"><strong>${m.yes}%</strong>${delta(m)}${lineChart(m)}</div>
    ${sides(m)}
    <div class="card-foot"><span>${icon("bars")} ${volume(m)} 交易量</span><span>${icon("time")} ${m.end.replaceAll("-", ".")} 截止</span></div>
    ${orderingStrip(m)}
  </article>`;
}
function renderGrid() {
  const search = byId("query").value.toLowerCase().trim();
  const sortBy = byId("sort").value;
  const includeFeature = !search && !savedOnly && category === "全部" && sortBy === "volume";
  byId("feature").hidden = !includeFeature;
  const matches = markets.filter((m,i) => {
    if (includeFeature && i === 0) return false;
    if (savedOnly && !saved.has(m.id)) return false;
    if (category !== "全部" && m.category !== category) return false;
    return [m.title, m.tags, m.category].join(" ").toLowerCase().includes(search);
  });
  const sorters = {
    volume: (a,b) => b.volume - a.volume,
    change: (a,b) => Math.abs(b.change) - Math.abs(a.change),
    deadline: (a,b) => a.end.localeCompare(b.end),
    price: (a,b) => b.yes - a.yes,
  };
  byId("grid").innerHTML = matches.sort(sorters[sortBy]).map(card).join("");
  byId("no-results").hidden = matches.length > 0;
  byId("no-results").querySelector("h2").textContent = savedOnly && !saved.size ? "还没有收藏的市场" : "没有匹配的市场";
  byId("markets-title").textContent = search ? "搜索结果" : savedOnly ? "我的收藏" :
    category !== "全部" ? category + "市场" : includeFeature ? "热门市场" : "全部市场";
  byId("saved").setAttribute("aria-pressed", String(savedOnly));
  for (const btn of document.querySelectorAll("[data-category]")) {
    btn.setAttribute("aria-pressed", String(!savedOnly && btn.dataset.category === category));
  }
}
function resetBrowse() {
  byId("query").value = "";
  byId("sort").value = "volume";
  savedOnly = false;
  category = "全部";
  renderGrid();
}
function initBrowse() {
  const categories = {"全部":"all", "体育":"sport", "加密货币":"crypto", "科技":"tech", "航天":"space", "文化":"music"};
  byId("category-list").innerHTML = Object.entries(categories).map(([name,glyph]) =>
    `<button data-category="${name}">${icon(glyph)} ${name}</button>`).join("");
  byId("category-list").onclick = event => {
    const btn = event.target.closest("[data-category]");
    if (!btn) return;
    category = btn.dataset.category;
    savedOnly = false;
    renderGrid();
  };
  byId("saved").onclick = () => {
    category = "全部";
    savedOnly = !savedOnly;
    renderGrid();
  };
  byId("clear-filter").onclick = resetBrowse;
  byId("sort").onchange = renderGrid;
  byId("query").oninput = () => {
    if (location.hash === "#portfolio") location.hash = "markets";
    renderGrid();
  };
  window.addEventListener("keydown", event => {
    if (event.key === "/" && !ticket.open && event.target.tagName !== "INPUT") {
      event.preventDefault();
      byId("query").focus();
    }
  });
  byId("explore-link").onclick = resetBrowse;
  byId("main").addEventListener("click", event => {
    const btn = event.target.closest("button");
    if (!btn) return;
    const data = btn.dataset;
    if (data.open) openTrade(data.open, data.choice, data.intent, data.panel);
    if (data.save) {
      if (saved.has(data.save)) saved.delete(data.save);
      else saved.add(data.save);
      try { localStorage.setItem(savedKey, JSON.stringify([...saved])); }
      catch { notify("收藏仅在本次页面打开期间保留。"); }
      renderSpotlight();
      renderGrid();
      const target = byId("feature").hidden ? byId("grid") : byId("markets");
      target.querySelector('[data-save="' + data.save + '"]')?.focus({preventScroll:true});
    }
  });
  renderSpotlight();
  renderGrid();
}

function positionList() {
  const positions = new Map();
  for (const trade of account.trades) {
    const key = trade.market + "/" + trade.side;
    if (!positions.has(key)) positions.set(key, {market:trade.market, side:trade.side, quantity:0});
    positions.get(key).quantity += trade.quantity * (trade.action === "buy" ? 1 : -1);
  }
  return [...positions.values()].filter(p => p.quantity > 0);
}
function sharesOwned(market, side, trades) {
  return trades.reduce((sum,t) => {
    if (t.market !== market || t.side !== side) return sum;
    return sum + (t.action === "buy" ? t.quantity : -t.quantity);
  }, 0);
}
function portfolioRow(trade, history) {
  const m = markets.find(x => x.id === trade.market);
  const side = trade.side;
  const price = history ? trade.price : quote(m,side);
  const value = price * trade.quantity;
  const time = history ? new Date(trade.at).toLocaleString("zh-CN", {month:"short",day:"numeric",hour:"2-digit",minute:"2-digit",second:"2-digit"}) : "";
  return `<div class="holding-row">
    <div class="holding-title">${thumbnail(m)}<div><button data-open="${m.id}" data-choice="${side}">${m.title}</button>
    <p><em class="${side}">${history ? actionName(trade.action)+" " : ""}${outcomeName(side)}</em> ${trade.quantity} 份 × ${points(price)} 积分</p></div></div>
    <div class="holding-total"><strong>${history ? (trade.action === "buy" ? "−" : "+") : ""}${points(value)}</strong>
    <span>${history ? time : "持仓价值"}</span></div>
    ${history ? "" : `<button class="secondary" data-open="${m.id}" data-choice="${side}" data-intent="sell">卖出</button>`}
  </div>`;
}
function renderAccount() {
  byId("balance").textContent = points(account.cash);
  const positions = positionList();
  const value = positions.reduce((sum,p) => sum + quote(markets.find(m=>m.id===p.market),p.side)*p.quantity, 0);
  const metrics = [["总资产",account.cash + value],["可用余额",account.cash],["持仓价值",value]];
  byId("summary").innerHTML = metrics.map(([label,amount]) =>
    `<div><span>${label} · 模拟积分</span><strong>${points(amount)}</strong></div>`).join("");
  const empty = text => `<div class="empty">${icon("wallet")}<h2>${text}</h2><a class="primary" href="#markets">去市场看看</a></div>`;
  byId("positions").innerHTML = positions.length ? positions.map(p=>portfolioRow(p,false)).join("") : empty("还没有持仓");
  byId("activity").innerHTML = account.trades.length ? account.trades.map(t=>portfolioRow(t,true)).join("") : empty("还没有成交记录");
  byId("positions-tab").textContent = "当前持仓 " + positions.length;
  byId("storage-note").textContent = memoryOnly ? "当前浏览器关闭了本地存储，模拟账户只在本页有效。" :
    publicSite ? "模拟账户保存在此浏览器，清除网站数据将重置账户。" :
      "此模拟账户保存在本地服务器中，连接同一服务的浏览器共享账户。";
}
function selectTab(history) {
  byId("positions-tab").setAttribute("aria-pressed",String(!history));
  byId("activity-tab").setAttribute("aria-pressed",String(history));
  byId("activity").hidden = !history;
  byId("positions").hidden = history;
}
function route() {
  const portfolio = location.hash === "#portfolio";
  byId("markets").hidden = portfolio;
  byId("portfolio").hidden = !portfolio;
  byId("explore-link").setAttribute("aria-current",portfolio ? "false" : "page");
  byId("portfolio-link").setAttribute("aria-current",portfolio ? "page" : "false");
  document.title = portfolio ? "我的持仓 · Pinomarket" : "Pinomarket · 预测市场";
  if (ticket.open && !processing) ticket.close();
  const target = location.hash.match(/^#(ordering|nodes)\/([a-z0-9-]+)$/);
  if (target && !processing && markets.some(m => m.id === target[2])) {
    openTrade(target[2], "yes", "buy", target[1]);
  }
  window.scrollTo(0,0);
}
function notify(message) {
  byId("error").textContent = message;
  byId("error").hidden = !message;
}
async function jsonRequest(url, options) {
  const response = await fetch(url,options);
  const body = await response.json();
  if (!response.ok) throw new Error(body.error || "服务暂时不可用，请重试。");
  return body;
}
function readBrowserAccount() {
  if (memoryOnly) return account;
  const data = localStorage.getItem(ledgerKey);
  if (!data) return initialAccount;
  const savedAccount = JSON.parse(data);
  if (!Number.isSafeInteger(savedAccount?.cash) || savedAccount.cash < 0 ||
      !Array.isArray(savedAccount.trades) || !savedAccount.trades.every(t =>
        markets.some(m => m.id === t?.market) && ["yes", "no"].includes(t.side) &&
        ["buy", "sell"].includes(t.action) && Number.isInteger(t.quantity) &&
        t.quantity >= 1 && t.quantity <= 10000 && Number.isInteger(t.price) &&
        Number.isSafeInteger(t.at))) {
    throw new Error("无法读取此浏览器中的模拟成交记录。");
  }
  return savedAccount;
}
function recordBrowserTrade(request) {
  const current = readBrowserAccount();
  if (current.trades.some(t => t.id === request.request_id)) return current;
  const {market,action,quantity,side} = request;
  const price = quote(markets.find(m => m.id === market),side);
  const total = price * quantity;
  if (action === "buy" && total > current.cash) throw new Error("可用余额不足。");
  if (action === "sell" && quantity > sharesOwned(market,side,current.trades)) throw new Error("当前可卖份额不足。");
  const trade = {market,action,quantity,side,price,total,id:request.request_id,at:Date.now()};
  const updated = {cash:current.cash + total * (action === "buy" ? -1 : 1),trades:[trade, ...current.trades]};
  if (!memoryOnly) localStorage.setItem(ledgerKey, JSON.stringify(updated));
  return updated;
}
function submitTrade(request) {
  if (publicSite) {
    if (navigator.locks) return navigator.locks.request(ledgerKey, () => recordBrowserTrade(request));
    return recordBrowserTrade(request);
  }
  return jsonRequest("./api/trades", {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify(request)});
}
async function refresh() {
  if (processing) return;
  try {
    const latest = publicSite ? readBrowserAccount() : await jsonRequest("./api/portfolio");
    if (processing) return;
    account = latest;
    renderAccount();
    if (ticket.open && !byId("trade-content").hidden) recalculate();
  } catch {
    notify("账户暂时无法读取。请刷新页面重试。");
  }
}
function maximum() {
  const {market,action,side} = order;
  if (action === "buy") return Math.min(10000, Math.floor(account.cash/quote(market,side)));
  return Math.min(10000,sharesOwned(market.id,side,account.trades));
}
function showTradeError(message) {
  byId("trade-error").hidden = !message;
  byId("trade-error").textContent = message;
}
function recalculate() {
  const {market,action,side} = order;
  const buy = action === "buy";
  const limit = maximum();
  const price = quote(market,side);
  const qty = byId("quantity").valueAsNumber;
  const valid = Number.isInteger(qty) && qty >= 1 && qty <= 10000;
  const amount = valid ? price * qty : null;
  byId("available").textContent = buy ? "可用 " + points(account.cash) + " 积分" : "可卖 " + limit + " 份";
  byId("unit-price").textContent = points(price) + " 积分";
  byId("total-label").textContent = buy ? "合计支付" : "预计收回";
  byId("total").textContent = valid ? points(amount) + " 积分" : "—";
  let error = "";
  if (!valid) error = "请输入 1 至 10,000 之间的整数份额。";
  else if (qty > limit) error = buy ? "模拟余额不足，请减少份额。" : "可卖份额不足，请检查所选方向和数量。";
  showTradeError(error);
  byId("place-order").disabled = processing || !!error;
  byId("place-order").textContent = processing ? "正在提交…" : "确认" + actionName(action) + "「" + outcomeName(side) + "」";
  for (const btn of document.querySelectorAll("#trade-form [data-action]")) {
    btn.setAttribute("aria-pressed", String(btn.dataset.action === action));
  }
  for (const btn of document.querySelectorAll("#trade-form [data-side]")) {
    const choice = btn.dataset.side;
    btn.setAttribute("aria-pressed",String(choice === side));
    btn.textContent = outcomeName(choice) + "  " + points(quote(market,choice));
  }
  for (const btn of document.querySelectorAll("#trade-form [data-qty]")) {
    const n = btn.dataset.qty === "all" ? limit : Number(btn.dataset.qty);
    btn.disabled = !limit || n > limit;
  }
  document.querySelector('[data-adjust="-1"]').disabled = qty <= 1;
  document.querySelector('[data-adjust="1"]').disabled = qty >= 10000;
}
function showChart(market) {
  const chart = byId("chart");
  const history = priceHistory(market);
  chart.innerHTML = lineChart(market,true) + '<output hidden></output>';
  const marker = chart.querySelector("output");
  chart.onpointermove = event => {
    const {left, width} = chart.getBoundingClientRect();
    const fraction = Math.max(0, Math.min(1, (event.clientX - left) / width));
    const index = Math.round(fraction * (history.length - 1));
    const hours = Math.round(24 * (1 - fraction));
    const label = hours ? hours + " 小时前" : "当前";
    marker.textContent = label + " · " + history[index].toFixed(1) + "%";
    marker.style.left = Math.max(22, Math.min(78, 100 * fraction)) + "%";
    marker.hidden = false;
  };
  chart.onpointerleave = () => { marker.hidden = true; };
}
function openTrade(id,side = "yes",action = "buy",panel = "trade") {
  const market = markets.find(item=>item.id===id);
  order = {market,action,side};
  pendingRequest = null;
  byId("trade-title").textContent = market.title;
  byId("event-kicker").textContent = market.category + "  /  " + market.end.replaceAll("-",".") + " 截止";
  byId("event-thumb").innerHTML = thumbnail(market);
  byId("event-price").textContent = market.yes + "%";
  byId("event-change").innerHTML = delta(market);
  showChart(market);
  byId("rule").textContent = market.rule;
  byId("quantity").value = action === "sell" ? maximum() : 10;
  byId("rules").open = true;
  showPanel(panel);
  ticket.showModal();
  ticket.scrollTop = 0;
}
function initTicket() {
  initOrdering();
  ticket.addEventListener("cancel", e => {if (processing) e.preventDefault();});
  byId("close").onclick = byId("continue").onclick = () => {if (!processing) ticket.close();};
  byId("view-trades").onclick = () => {
    ticket.close();
    selectTab(order.action === "sell");
    location.hash = "portfolio";
  };
  ticket.addEventListener("click", event => {
    if (event.target !== ticket || processing) return;
    const rect = ticket.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) ticket.close();
  });
  const form = byId("trade-form");
  const qty = byId("quantity");
  form.addEventListener("click",event => {
    const btn = event.target.closest('button[type="button"]');
    if (!btn || processing) return;
    const {side,action,qty:fixed,adjust} = btn.dataset;
    if (side) order.side = side;
    if (action) order.action = action;
    if (order.action === "sell" && (action || side)) qty.value = maximum() || 1;
    if (fixed) qty.value = fixed === "all" ? maximum() : Number(fixed);
    if (adjust) qty.value = Math.max(1, (qty.valueAsNumber || 0) + Number(adjust));
    pendingRequest = null;
    recalculate();
  });
  qty.oninput = () => {pendingRequest = null; recalculate();};
  form.onsubmit = async event => {
    event.preventDefault();
    if (processing || !form.reportValidity() || byId("place-order").disabled) return;
    const {market,side,action} = order;
    const quantity = qty.valueAsNumber;
    if (!pendingRequest) pendingRequest = {market:market.id, action, side, quantity, request_id:crypto.randomUUID()};
    processing = true;
    qty.readOnly = true;
    form.inert = true;
    recalculate();
    try {
      account = await submitTrade(pendingRequest);
      const receipt = account.trades.find(t=>t.id === pendingRequest.request_id);
      byId("outcome").textContent = `${actionName(action)}「${outcomeName(side)}」${quantity} 份，${action==="buy" ? "支付" : "收回"} ${points(receipt.total)} 积分`;
      byId("cash-after").textContent = "可用余额 " + points(account.cash) + " 积分";
      byId("trade-content").hidden = true;
      byId("ticket-nav").hidden = true;
      byId("completed").hidden = false;
      byId("view-trades").textContent = action === "buy" ? "查看持仓" : "查看成交";
      byId("view-trades").focus();
      pendingRequest = null;
      renderAccount();
    } catch (error) {
      showTradeError(error instanceof TypeError ? "连接中断，可重试同一笔订单。" : error.message);
    } finally {
      processing = false;
      qty.readOnly = false;
      form.inert = false;
      byId("place-order").disabled = false;
      byId("place-order").textContent = "确认" + actionName(action) + "「" + outcomeName(side) + "」";
    }
  };
}
async function start() {
  try {
    try {
      saved = new Set(JSON.parse(localStorage.getItem(savedKey) || "[]"));
      localStorage.setItem("pinomarket.storage-test","1");
      localStorage.removeItem("pinomarket.storage-test");
    } catch { memoryOnly = publicSite; }
    [markets] = await Promise.all([jsonRequest("./markets.json"), loadTrials()]);
    account = publicSite ? readBrowserAccount() : await jsonRequest("./api/portfolio");
    byId("positions-tab").onclick = () => selectTab(false);
    byId("activity-tab").onclick = () => selectTab(true);
    initBrowse();
    initTicket();
    renderAccount();
    route();
    window.addEventListener("hashchange",route);
    window.addEventListener("storage",e=>{if (e.key === ledgerKey) refresh();});
    window.addEventListener("focus",refresh);
    if (memoryOnly) notify("本次交易仅在当前页面保留，请开启网站存储以保存持仓。");
  } catch {
    notify("暂时无法读取市场或模拟账户，请刷新重试。");
  } finally {
    byId("loading").hidden = true;
  }
}
start();
