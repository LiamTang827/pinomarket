(() => {
  "use strict";
  const root = document.getElementById("explorer");
  const esc = value => Pino.esc(String(value));
  const params = new URLSearchParams(location.search);
  const glyphs = {
    search: "M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0M15 15l6 6",
    next: "M9 5l7 7-7 7", back: "M21 12H3m7-7-7 7 7 7",
    check: "M5 12l4 4L19 6", copy: "M8 8h13v13H8zM16 5V3H3v13h2",
    verified: "M12 2 3 6v5c0 6 5 9 9 11 4-2 9-5 9-11V6zM8 12l3 3 5-6",
    download: "M4 16v5h16v-5M12 3v12m-5-5 5 5 5-5",
    node: "M15 5a3 3 0 1 1-6 0 3 3 0 0 1 6 0M7 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0M23 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0M5.5 15.3l5-7.7m3 0 5 7.7M7 18h10",
  };
  const icon = key => `<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${glyphs[key]}"/></svg>`;
  const compact = text => esc(text.slice(0, 9) + "…" + text.slice(-6));
  const credits = cents => (cents / 100).toFixed(2);
  const label = owner => owner === "alice" ? "Alice" : "Bob";
  const card = market => `<span class="ex-thumb">${Pino.thumb(market)}</span>`;
  const source = b => b.source === "local" ? "本机运行" : "公开归档";
  const checkMark = `<span class="ex-check">${icon("verified")} 已核验</span>`;
  const copy = (text, name) => `<button type="button" class="ex-copy" title="复制${name}" aria-label="复制${name}" data-copy="${esc(text)}">${icon("copy")}</button>`;
  const route = values => {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(values)) if (value) query.set(key,value);
    return "./explorer.html" + (query.size ? "?" + esc(query.toString()) : "");
  };
  const timeOf = ns => new Date(Number(BigInt(ns) / 1000000n)).toISOString();
  const fullTime = ns => timeOf(ns).slice(11,19) + "." + ns.slice(-9);
  const stamp = b => timeOf(b.orders[0].timeNs).slice(0,19).replace("T", " ");
  const count = (b,key) => b.peers.filter(p=>p[key]).length;

  function matches(b, market, input) {
    const term = input.trim();
    if (!term) return true;
    if (/^#\d+$/.test(term)) return Number(term.slice(1)) === b.lockHeight;
    if (String(b.lockHeight) === term) return true;
    const lower = term.toLowerCase();
    const marketFields = [market.id, market.title, market.tags, market.category, market.short];
    if (marketFields.some(field=>field?.toLowerCase().includes(lower))) return true;
    if (/^\d{1,2}$/.test(term)) return false;
    const fields = [b.lockId, b.context, b.runId, stamp(b), ...b.orders.flatMap(o=>[o.owner,o.packet]), ...b.peers.map(p=>p.id)];
    return fields.some(field=>field?.toLowerCase().includes(lower)) || b.peers.some(p=>p.key.includes(term));
  }

  function listPage(markets, batches, marketById, filters, local) {
    document.title = "批次浏览器 · Pinomarket";
    const options = markets.map(m => `<option value="${esc(m.id)}">${esc(m.short)}</option>`).join("");
    root.innerHTML = `<div class="ex-top">
      <div><h1>批次浏览器</h1><p>追踪密文从节点受理到锁序成交的过程。每轮试验在独立的测试网络运行。</p></div>
      <dl class="ex-totals">
        <div><dt>试验市场</dt><dd>${new Set(batches.map(b=>b.market)).size}</dd></div>
        <div><dt>已核验批次</dt><dd>${batches.length}</dd></div>
        <div><dt>密文订单</dt><dd>${batches.reduce((sum,b)=>sum+b.orders.length,0)}</dd></div>
      </dl>
    </div>
    <section class="surface ex-results" aria-label="筛选与查询">
      <div class="ex-controls">
        <label>${icon("search")}<input id="ex-query" type="search" maxlength="180" autocomplete="off" aria-label="搜索批次" placeholder="市场、批次、密文、节点公钥或高度"></label>
        <select id="ex-market" aria-label="筛选市场"><option value="">全部市场</option>${options}</select>
        <select id="ex-source" aria-label="筛选来源"><option value="">全部来源</option><option value="archive">公开归档</option><option value="local">本机运行</option></select>
      </div>
      <div class="ex-summary"><span id="ex-count" role="status"></span>
        <button id="ex-clear" type="button">清除筛选</button>
        <select id="ex-sort" aria-label="按首单证书时间排序"><option value="">最新优先</option><option value="oldest">最早优先</option></select>
      </div>
      <div class="ex-grid ex-labels"><span>市场 / 批次 ID</span><span>首单证书时间 · UTC</span>
        <span>锁定高度</span><span>订单</span><span>验证节点</span><span>来源</span><span>执行证明</span></div>
      <div id="ex-rows"></div>
    </section>
    <p class="ex-note">锁定高度只在各自网络内有效。公开归档仅含已完成的协议试验，模拟账户的即时成交不在此列。
      <a href="./verify.html">查看限价对照试验 ↗</a></p>`;
    const get = id => document.getElementById("ex-"+id);
    const keys = {q:"query",market:"market",source:"source",sort:"sort"};
    function refresh() {
      for (const [name,id] of Object.entries(keys)) filters[name] = get(id).value;
      const search = new URLSearchParams(Object.entries(filters).filter(([,value])=>value));
      history.replaceState(null,"", location.pathname + (search.size ? "?" + search : ""));
      const results = batches.filter(b =>
        (!filters.market || filters.market === b.market) && (!filters.source || filters.source === b.source) &&
        matches(b, marketById.get(b.market), filters.q));
      if (filters.sort === "oldest") results.reverse();
      get("count").textContent = `共 ${results.length} 个批次`;
      get("clear").hidden = !(filters.market || filters.q || filters.source);
      const archiveOnly = filters.source === "local" && !local;
      get("rows").innerHTML = results.map(b=>{
        const m = marketById.get(b.market);
        return `<a class="ex-grid ex-row" href="${route({...filters,batch:b.lockId})}">
          <div class="ex-name">${card(m)}<div><strong>${esc(m.short)}</strong><code title="${esc(b.lockId)}">${compact(b.lockId)}</code></div></div>
          <span class="ex-date">${stamp(b)}<span class="ex-tiny"> UTC</span></span>
          <span class="ex-height"><span class="ex-tiny">高度 </span>#${b.lockHeight}</span>
          <span class="ex-amount">${b.orders.length} 笔</span>
          <span class="ex-nodes">${icon("node")} ${b.nodes}<span class="ex-tiny">节点</span></span>
          <span class="ex-origin">${source(b)}</span>${checkMark}${icon("next")}
        </a>`;
      }).join("") || `<div class="ex-empty">
        <h2>${archiveOnly ? "公开站只展示归档批次" : "没有匹配的批次"}</h2>
        <p>${archiveOnly ? "启动本地版后，可以在本地浏览器中查看自己运行的批次。" : "试试市场名称、Alice、密文 ID 或 # 加锁定高度。"}</p>
        <a href="./validators.html">前往验证节点 →</a></div>`;
    }
    for (const [key,id] of Object.entries(keys)) {
      get(id).value = filters[key];
      get(id).addEventListener(key==="q"?"input":"change",refresh);
    }
    get("clear").onclick = () => {
      for (const id of Object.values(keys)) get(id).value = "";
      refresh();
      get("query").focus();
    };
    refresh();
  }

  function orders(b) {
    const [first, second] = b.orders;
    const delta = BigInt(second.timeNs) - BigInt(first.timeNs);
    const why = delta === 0n ? "两笔证书时间相同，按密文 ID 升序排列。" :
      `${label(first.owner)} 的时间证书早 ${(Number(delta)/1e6).toFixed(6).replace(/\.?0+$/,"")} 毫秒，排在第一位。`;
    return `<section class="surface ex-block">
      <div class="ex-heading"><h2>批内执行顺序</h2><span>证书时间优先</span></div>
      <p>${why}本批次按每份 ${credits(b.price)} 积分买入「是」。</p>
      <div class="ex-orders">${b.orders.map((o,i)=>`<article class="ex-order">
        <div><span class="ex-rank">${i+1}</span><strong>${label(o.owner)}</strong>
          <span class="ex-status">${o.quantity===o.filled?"全部成交":"部分成交"}</span></div>
        <dl><div><dt>证书时间 · UTC</dt><dd><code>${fullTime(o.timeNs)}</code></dd></div>
          <div><dt>成交 / 申请</dt><dd>${o.filled} / ${o.quantity} 份</dd></div>
          <div><dt>支付积分</dt><dd>${credits(o.cost)}</dd></div></dl>
        <div class="ex-id"><span>密文 ID</span><code>${esc(o.packet)}</code>${copy(o.packet, label(o.owner)+" 密文 ID")}</div>
      </article>`).join("")}</div>
      <p>证书记录入口声明并经节点核验的时间。共识先锁定两笔密文的顺序，节点再提供解密份额。</p>
    </section>`;
  }

  function contributions(b) {
    const columns = [["voted","计时签名"],["promised","受理承诺"],["listed","名单收录"],["shared","解密份额"]];
    return `<section class="surface ex-block">
      <div class="ex-heading"><h2>Alice 的受理记录</h2><span>${b.nodes} 个节点</span></div>
      <p>获得 ${count(b,"promised")} 份受理承诺。时间签名和受理承诺的门槛各为 ${b.quorum} 份，解密至少需要 ${b.threshold} 份。</p>
      <table class="ex-peers"><thead><tr><th>验证节点</th>${columns.map(([key,title])=>`<th>${title}<b>${count(b,key)}</b></th>`).join("")}</tr></thead>
      <tbody>${b.peers.map(p=>`<tr>
        <th scope="row"><a title="${esc(p.key)}" href="./validators.html?market=${encodeURIComponent(b.market)}&amp;node=${encodeURIComponent(p.id)}&amp;batch=${encodeURIComponent(b.lockId)}">${esc(p.id)} ↗</a></th>
        ${columns.map(([key])=>`<td>${p[key]?`<span class="ex-signed" aria-label="有记录">${icon("check")}</span>`:'<span aria-label="无记录">—</span>'}</td>`).join("")}
      </tr>`).join("")}</tbody></table>
      <p>表格只显示 Alice 这笔订单的证据。证明中的批次快照也记录了 Bob 的顺序和成交，但不包含他的受理回执。</p>
      <button type="button" id="ex-verify" class="primary">${icon("verified")} 核验受理签名</button>
      <p id="ex-verdict" role="status">在浏览器中检查 Alice 的受理承诺。完整核验请使用下方命令。</p>
      <details><summary>节点签名公钥</summary>${b.peers.map(p=>`<div class="ex-id"><span>${esc(p.id)}</span><code>${esc(p.key)}</code>${copy(p.key,esc(p.id)+" 的公钥")}</div>`).join("")}</details>
    </section>`;
  }

  function proof(b) {
    const command = `./bin/pinocchio network verify-order-proof -dir observer -proof observer/alice-proof.json -packet-id ${b.packet}`;
    return `<section class="surface ex-block ex-proof">
      <div class="ex-heading"><h2>独立复核</h2>${checkMark}</div>
      <div class="ex-downloads">
        <a download="manifest.json" href="${esc(b.manifest)}">${icon("download")} 网络清单</a>
        <a download="alice-proof.json" href="${esc(b.proof)}">${icon("download")} 订单证明</a>
      </div>
      <p>确认信任这轮网络清单后，把两份文件放在仓库的 <code>observer</code> 目录中。在仓库根目录使用已构建的验证器复核 Alice 的订单。</p>
      <div class="ex-command"><code>${esc(command)}</code><button id="ex-command" data-copy="${esc(command)}">复制命令</button></div>
      <div class="ex-id"><span>网络标识</span><code>${esc(b.context)}</code>${copy(b.context,"网络标识")}</div>
    </section>`;
  }

  function batchPage(batch, market, filters) {
    document.title = "批次详情 · Pinomarket";
    const back = `<a class="ex-back" href="${route(filters)}">${icon("back")} 返回批次列表</a>`;
    if (!batch) {
      root.innerHTML = back + `<div class="surface ex-empty"><h1>找不到这份批次记录</h1>
        <p>请检查批次 ID。由本机生成的记录只在原本地服务中可见。</p></div>`;
      return;
    }
    root.innerHTML = `${back}
      <section class="surface ex-block ex-batch">
        <div class="ex-name">${card(market)}<div><h1>${esc(market.title)}</h1>
          <p>${source(batch)} · 第 ${batch.round} 轮 · 锁定高度 #${batch.lockHeight} · ${stamp(batch)} UTC</p></div>
          <a href="./#ordering/${encodeURIComponent(market.id)}">市场归档回放 ↗</a>
        </div>
        <div class="ex-id"><span>批次 ID</span><code>${esc(batch.lockId)}</code>${copy(batch.lockId,"批次 ID")}</div>
      </section>
      <div class="ex-layout">${orders(batch)}${contributions(batch)}</div>
      ${proof(batch)}
      <span role="status" id="ex-toast" hidden></span>`;
    const verify = document.getElementById("ex-verify");
    const verdict = document.getElementById("ex-verdict");
    verify.onclick = async () => {
      verify.disabled = true;
      verdict.dataset.state = "checking";
      verdict.textContent = "正在读取清单并核对签名…";
      try {
        const result = await window.checkPromises(batch);
        verdict.dataset.state = "passed";
        verdict.textContent = `Alice 的 ${result.count} 份受理签名均有效。签署节点为 ${result.nodes.join("、")}。`;
      } catch (error) {
        verdict.dataset.state = "failed";
        verdict.textContent = error.message;
      } finally {
        verify.disabled = false;
      }
    };
    let timer;
    root.addEventListener("click", async event=>{
      const button = event.target.closest("[data-copy]");
      if (!button) return;
      const ok = await Pino.copy(button.dataset.copy);
      const toast = document.getElementById("ex-toast");
      toast.textContent = ok ? "已复制" : "请选中文字手动复制";
      toast.hidden = false;
      clearTimeout(timer);
      timer = setTimeout(()=>{toast.hidden = true;},2000);
    });
  }

  async function start() {
    root.innerHTML = '<p class="ex-empty" role="status">正在读取批次…</p>';
    const {markets, batches, local} = await Pino.data();
    const marketById = new Map(markets.map(m=>[m.id,m]));
    const filters = {q:params.get("q") || "", market:params.get("market") || "",
      source:params.get("source") || "", sort:params.get("sort") || ""};
    if (params.has("batch")) {
      const batch = batches.find(item=>item.lockId===params.get("batch"));
      batchPage(batch,marketById.get(batch?.market),filters);
    } else {
      // Block heights from independently initialized networks have no global order.
      const recent = [...batches].sort((a,b)=>Number(BigInt(b.orders[0].timeNs) - BigInt(a.orders[0].timeNs)));
      listPage(markets,recent,marketById,filters,local);
    }
  }

  start().catch(()=>{
    root.innerHTML = '<div class="surface ex-empty"><h1>无法读取批次记录</h1><p>请检查服务连接后重试。</p><a href="">重新加载</a></div>';
  });
})();
