"use strict";

const archiveMode = document.querySelector('meta[name="pinomarket-mode"]')?.content === "archive";
const $ = (id) => document.getElementById(id);
const form = $("order-form");
const storeKey = "pinomarket.showcase.current-run.v1";
const receiptTabs = $("receipt-tabs");
let historical = null;
let current = null;
let activeID = null;
let selected = "example";
let busyID = null;
let submitting = false;
let needTicketParams = false;
let pollTimer = null;
let exampleError = "";
const cases = {
  "bob-first": { path: "./api/example.json", explanation: "Bob 的订单先执行，买走了 7 份。轮到 Alice 时，10 份库存只剩 3 份。" },
  "alice-first": { path: "./api/first-example.json", explanation: "两人都愿意按每份 60 分买入。Alice 的订单先执行，买足了 7 份，Bob 买到剩余的 3 份。" },
  "below-price": { path: "./api/limit-example.json", explanation: "Bob 先买走 7 份。还有 3 份可买，但 Alice 最多愿付 59 分，低于 60 分卖价，因此没有成交。" },
};
let exampleCase = "bob-first";
let exampleRequest = 0;

const stageNames = {
  starting: "启动节点", admitting: "提交密文", admitted: "已获受理", locked: "批次已锁定",
  verifying: "核验中", verified: "核验完成", failed: "试验中断",
};
const statusNames = {
  filled: "全部成交", partially_filled: "部分成交", limit_not_met: "超出限价",
  no_inventory: "库存不足", insufficient_funds: "余额不足", duplicate: "重复订单",
  cancelled: "已撤单", invalid: "无效订单", unauthorized: "未经授权", unknown_account: "未知账户",
};

function element(tag, text, className) {
  const item = document.createElement(tag);
  if (text !== undefined && text !== null) item.textContent = text;
  if (className) item.className = className;
  return item;
}
function showNotice(message) {
  $("form-notice").textContent = message || "";
  $("form-notice").hidden = !message;
}
function saveID(id) {
  try {
    if (id) localStorage.setItem(storeKey, id);
    else localStorage.removeItem(storeKey);
  } catch { /* The page also works without browser storage. */ }
}
function savedID() {
  try { return localStorage.getItem(storeKey); } catch { return null; }
}
async function request(path, options) {
  const response = await fetch(path, { cache: "no-store", ...options });
  let data;
  try { data = await response.json(); }
  catch { throw new Error("服务暂时无法返回试验数据，请稍后重试。"); }
  if (!response.ok) {
    const error = new Error(data.error || ("服务返回 HTTP " + response.status));
    error.status = response.status;
    error.runID = data.run_id;
    throw error;
  }
  return data;
}
function updateTicket() {
  const quantity = $("quantity").valueAsNumber;
  const limit = $("limit").valueAsNumber;
  $("budget").textContent = form.checkValidity() ? (quantity * limit).toLocaleString("zh-CN") : "—";
  const running = Boolean(current && !["verified", "failed"].includes(current.stage));
  const locked = submitting || running;
  for (const input of [$("quantity"), $("limit")]) input.readOnly = locked;
  for (const btn of form.querySelectorAll("[data-step]")) {
    const input = $(btn.dataset.for);
    const down = Number(btn.dataset.step) < 0;
    btn.disabled = locked || (down ? input.valueAsNumber <= Number(input.min) : input.valueAsNumber >= Number(input.max));
  }
  $("submit").disabled = locked;
  $("submit").firstElementChild.textContent = submitting ? "正在提交…" : (running ? "本轮试验进行中" : "提交加密测试订单");
}
for (const btn of form.querySelectorAll("[data-step]")) {
  btn.addEventListener("click", () => {
    const input = $(btn.dataset.for);
    const value = Number.isFinite(input.valueAsNumber) ? input.valueAsNumber : Number(input.min);
    input.value = Math.max(Number(input.min), Math.min(Number(input.max), value + Number(btn.dataset.step)));
    updateTicket();
  });
}
form.addEventListener("input", updateTicket);

function row(label, value) {
  const wrapper = element("div", null, "paper-row");
  wrapper.append(element("dt", label), element("dd", value));
  return wrapper;
}
function safeArtifact(path) {
  if (typeof path !== "string" || !path) return null;
  try {
    const url = new URL(path, document.baseURI);
    return url.origin === location.origin && ["http:", "https:"].includes(url.protocol) ? url.href : null;
  } catch { return null; }
}
function renderArtifacts(artifacts) {
  const links = [];
  for (const [key, label] of [["proof", "订单证明"], ["manifest", "公开清单"], ["receipt", "受理回执"]]) {
    const href = safeArtifact(artifacts && artifacts[key]);
    if (!href) continue;
    const link = element("a", "↓ " + label);
    link.href = href;
    link.download = "";
    link.title = "下载" + label + " JSON";
    links.push(link);
  }
  $("artifact-links").replaceChildren(...links);
}
function setStamp(verified, copy) {
  const stamp = $("stamp");
  stamp.textContent = copy;
  stamp.dataset.state = verified ? "verified" : "pending";
}
function renderReceipt() {
  const isExample = selected === "example";
  const data = isExample ? historical : current;
  const body = $("receipt-body");
  $("offline-help").hidden = true;
  $("verify-copy-status").textContent = "";
  receiptTabs.hidden = !current;
  $("sample-caption").hidden = !!current;
  for (const tab of receiptTabs.querySelectorAll("button")) {
    tab.setAttribute("aria-pressed", String(selected === tab.dataset.receipt));
  }
  $("paper-source").textContent = isExample ? "公开历史样本" : "本轮试验 · Alice";
  $("paper-ref").textContent = "ORDER RECEIPT";
  $("retry-example").hidden = !isExample || !exampleError;
  const orders = Array.isArray(data?.orders) ? data.orders : [];
  const alice = orders.find((order) => order.order_ref?.startsWith("alice:"));
  if (!alice?.verified || data.stage !== "verified") {
    const stopped = data?.stage === "failed";
    setStamp(false, stopped ? "已中断" : (isExample ? "待加载" : "待核验"));
    const message = isExample ? (exampleError || "正在读取公开样本…")
      : (stopped ? "本轮试验未能生成已核验的成交结果。" : "订单执行并完成验证后，这里会列出批内位置和成交结果。");
    body.replaceChildren(element("p", message, "paper-loading"));
    if (!isExample && data?.artifacts?.receipt) {
      body.append(element("p", "现在可以下载受理回执，保存节点对这笔密文的签名承诺。批内位置及成交结果将在最终证明中核验。", "paper-extra"));
    }
    renderArtifacts(isExample ? null : data?.artifacts);
    return;
  }
  setStamp(true, "已核验");
  $("paper-ref").textContent = alice.order_ref.toUpperCase();
  const quantity = data.quantity ?? 7;
  const result = alice.result || {};
  const rows = element("dl", null, "paper-rows");
  rows.append(
    row("签名受理承诺", String(alice.promises) + " 份" + (alice.quorum ? " · 达到门槛" : "")),
    row("执行位置", "第 " + alice.service_number + " 批 · 第 " + alice.position + " 位"),
    row("申请买入", quantity + " 份 · 限价 " + (data.limit ?? 60) + " 分"),
    row("实际支出", (result.cost_cents ?? "—") + " 模拟分币"),
  );
  const outcome = element("div", null, "paper-outcome");
  const fill = element("span");
  fill.append(element("b", result.filled ?? "—"), element("small", " / " + quantity + " 份"));
  outcome.append(element("strong", statusNames[result.status] || result.status || "成交结果"), fill);
  const hash = alice.packet_id || "";
  const anchor = element("div", null, "paper-anchor");
  const digest = element("code", hash.length > 25 ? hash.slice(0, 12) + "…" + hash.slice(-8) : hash);
  digest.title = hash;
  anchor.append(element("span", "密文标识"), digest);
  body.replaceChildren(rows, outcome, anchor);
  const bob = orders.find((order) => order.verified && order.order_ref?.startsWith("bob:"));
  if (bob) body.append(element("p", "同批 Bob 排在第 " + bob.position + " 位，成交 " + bob.result.filled + " 份。", "paper-extra"));
  renderArtifacts(data.artifacts);
  if (/^[0-9a-f]{64}$/.test(hash) && safeArtifact(data.artifacts?.proof) && safeArtifact(data.artifacts?.manifest)) {
    $("verify-command").textContent = "./bin/pinocchio network verify-order-proof -dir observer -proof observer/alice-proof.json -packet-id " + hash;
    $("offline-help").hidden = false;
  }
}
$("copy-verify").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("verify-command").textContent);
    $("verify-copy-status").textContent = "已复制。";
  } catch {
    $("verify-copy-status").textContent = "请选中上方命令并复制。";
  }
});
receiptTabs.addEventListener("click", (event) => {
  const button = event.target.closest("button[data-receipt]");
  if (!button) return;
  selected = button.dataset.receipt;
  renderReceipt();
});
function renderAllocation(market) {
  const target = $("case-allocation");
  const groups = [
    { name: "Alice", count: market.yes_shares.alice, color: "alice" },
    { name: "Bob", count: market.yes_shares.bob, color: "bob" },
    { name: "未售出", count: market.locked_seller_inventory, color: "remaining" },
  ];
  const strip = element("div", null, "share-strip");
  strip.setAttribute("aria-hidden", "true");
  const legend = element("ul", null, "share-legend");
  for (const group of groups) {
    for (let i = 0; i < group.count; i++) strip.append(element("i", null, group.color));
    legend.append(element("li", group.name + " " + group.count + " 份", group.color));
  }
  target.replaceChildren(element("p", cases[exampleCase].explanation), strip, legend);
  target.hidden = false;
}
async function loadExample() {
  const sequence = ++exampleRequest;
  historical = null;
  exampleError = "";
  renderReceipt();
  $("case-allocation").hidden = true;
  const path = cases[exampleCase].path;
  try {
    const loaded = await request(archiveMode ? path : "/api/example");
    if (sequence !== exampleRequest) return;
    if (!loaded.orders?.some((order) => order.verified)) throw new Error("服务暂未提供可核验的公开样本。");
    if (archiveMode) {
      const proofPath = safeArtifact(loaded.artifacts?.proof);
      if (!proofPath) throw new Error("样本缺少公开证明。");
      const proof = await request(proofPath);
      if (sequence !== exampleRequest) return;
      const market = proof.snapshot?.market;
      const counts = [market?.yes_shares?.alice, market?.yes_shares?.bob, market?.locked_seller_inventory];
      if (!counts.every((n) => Number.isInteger(n) && n >= 0) || counts.reduce((a, b) => a + b, 0) !== 10) {
        throw new Error("无法读取样本中的库存分配。");
      }
      renderAllocation(market);
    }
    historical = loaded;
  } catch (error) {
    if (sequence !== exampleRequest) return;
    historical = null;
    exampleError = "公开样本读取失败。" + error.message;
  }
  renderReceipt();
}
$("retry-example").addEventListener("click", loadExample);

const stageIndex = { starting: 0, admitting: 1, admitted: 1, locked: 2, verifying: 3, verified: 3 };
function renderProgress() {
  $("run-progress").hidden = !current;
  if (!current) return;
  const stage = current.stage;
  $("stage-label").textContent = stageNames[stage] || "等待进度";
  const index = stageIndex[stage] ?? -1;
  for (const [i, item] of Array.from($("stages").children).entries()) item.classList.toggle("reached", i <= index);
  const notes = {
    starting: "正在为这次试验启动独立节点，请稍候。",
    admitting: "Alice 和 Bob 的测试钱包正在提交加密订单。",
    admitted: "节点已签署受理承诺，正在等待同轮订单完成登记。",
    locked: "批内顺序已固定，验证节点随后发布解密份额。",
    verifying: "正在核对签名区块、订单位置与成交记录。",
    verified: "本轮已完成。可在验单记录中查看成交和下载验证材料。",
    failed: current.error || "服务未能完成这一轮试验，可以重新提交。",
  };
  const details = [notes[stage] || "正在读取运行状态。"];
  if (Number.isInteger(current.promises)) details.push("受理承诺 " + current.promises + " 份。");
  if (Number.isInteger(current.lock_height) && current.lock_height > 0) details.push("锁定高度 " + current.lock_height + "。");
  $("run-detail").textContent = details.join(" ");
}
function displayRun(data, selectResult) {
  current = data;
  if (needTicketParams && Number.isInteger(data.quantity) && Number.isInteger(data.limit)) {
    $("quantity").value = data.quantity;
    $("limit").value = data.limit;
    needTicketParams = false;
  }
  if (selectResult && data.stage === "verified") selected = "live";
  renderProgress();
  renderReceipt();
  updateTicket();
}
function schedulePoll(id, delay = 1200) {
  clearTimeout(pollTimer);
  pollTimer = setTimeout(() => poll(id), delay);
}
async function poll(id) {
  if (id !== activeID) return;
  try {
    const snapshot = await request("/api/runs/" + encodeURIComponent(id));
    if (id !== activeID) return;
    const wasPending = current && !["verified", "failed"].includes(current.stage);
    displayRun(snapshot, wasPending && selected === "live");
    $("resume").hidden = true;
    showNotice("");
    if (!["verified", "failed"].includes(snapshot.stage)) schedulePoll(id);
  } catch (error) {
    if (id !== activeID) return;
    if (error.status === 404 || error.status === 410) {
      saveID(null);
      activeID = null;
      current = null;
      selected = "example";
      renderProgress();
      renderReceipt();
      updateTicket();
      showNotice("之前的试验记录已不可用，你可以开始新一轮。");
    } else {
      showNotice("暂时无法读取试验进度，将继续重试。" + error.message);
      $("resume").hidden = false;
      schedulePoll(id, 4500);
    }
  }
}
function follow(id, snapshot, openLive = false) {
  if (typeof id !== "string" || !id) return;
  clearTimeout(pollTimer);
  activeID = id;
  needTicketParams = true;
  saveID(id);
  $("view-busy").hidden = true;
  $("resume").hidden = true;
  if (openLive) selected = "live";
  displayRun(snapshot || { id, stage: "starting", mode: "live" }, false);
  poll(id);
}
$("resume").addEventListener("click", () => {
  clearTimeout(pollTimer);
  if (activeID) poll(activeID);
});
$("view-busy").addEventListener("click", () => {
  if (busyID) follow(busyID, null, true);
});
form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (archiveMode || submitting || $("submit").disabled || !form.reportValidity()) return;
  const quantity = $("quantity").valueAsNumber;
  const limit = $("limit").valueAsNumber;
  submitting = true;
  busyID = null;
  $("view-busy").hidden = true;
  showNotice("");
  updateTicket();
  try {
    const data = await request("/api/runs", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ quantity, limit }),
    });
    if (typeof data.id !== "string" || !data.id) throw new Error("服务返回的试验编号缺失。");
    follow(data.id, { mode: "live", stage: "starting", quantity, limit, ...data }, true);
  } catch (error) {
    if (error.status === 409) {
      busyID = error.runID || null;
      $("view-busy").hidden = !busyID;
      showNotice("已有一轮试验正在运行，请在它完成后再提交。");
    } else showNotice("提交失败。" + error.message);
  } finally {
    submitting = false;
    updateTicket();
  }
});

if (archiveMode) {
  document.body.classList.add("archive");
  form.hidden = true;
  $("archive-guide").hidden = false;
  $("trade-title").textContent = "试验条件";
  $("archive-picks").hidden = false;
  $("archive-picks").addEventListener("click", (event) => {
    const picked = event.target.closest("button[data-example-case]");
    if (!picked || picked.dataset.exampleCase === exampleCase) return;
    exampleCase = picked.dataset.exampleCase;
    for (const option of $("archive-picks").querySelectorAll("button")) {
      option.setAttribute("aria-pressed", String(option === picked));
    }
    loadExample();
  });
  $("intro-copy").textContent = "同样以每份 60 分申请买入 7 份，为什么 Alice 有时买到 7 份，有时只买到 3 份？切换真实试验，看看顺序与限价怎样改变成交。";
  document.querySelector(".skip").href = "#receipt";
  document.querySelector(".skip").textContent = "跳到验单记录";
  $("copy-command").addEventListener("click", async () => {
    const status = $("copy-status");
    try {
      await navigator.clipboard.writeText("./scripts/showcase.sh");
      status.textContent = "已复制启动命令。";
    } catch {
      status.textContent = "请选中上方命令并复制。";
    }
    status.hidden = false;
  });
}
updateTicket();
loadExample();
const previous = archiveMode ? null : savedID();
if (previous) follow(previous, null);
