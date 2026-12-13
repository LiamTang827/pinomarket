"use strict";

(() => {
  const {esc, thumb, request, local} = Pino;
  const $ = id => document.getElementById(id);
  const view = $("validators");
  const setup = "https://github.com/LiamTang827/pinomarket/blob/main/README.zh-CN.md#启动本地市场";
  const guide = "https://github.com/LiamTang827/pinomarket/blob/main/docs/ORDERING_PILOT.zh-CN.md#邀请其他人运行节点";
  const stages = {
    starting:"正在启动", ready:"等待发起批次", admitting:"提交加密订单", admitted:"已获受理承诺",
    locked:"已锁定顺序", verifying:"离线核验中", stopping:"正在停止", stopped:"已停止",
    failed:"运行中断", verified:"已核验"
  };
  const duties = [
    ["voted","时间签名","为入口声明的时间投票"],
    ["promised","受理承诺","承诺把密文列入本轮名单"],
    ["listed","名单收录","被采纳的名单包含该笔订单"],
    ["shared","解密份额","锁序后提交有效解密份额"]
  ];
  const clock = ts => new Date(ts).toLocaleString("zh-CN", {month:"2-digit", day:"2-digit", hour:"2-digit", minute:"2-digit", second:"2-digit",hour12:false});
  const short = value => esc(value.slice(0,8)+"…"+value.slice(-6));
  const go = '<span aria-hidden="true">→</span>';
  const chevron = '<svg width="15" height="15" viewBox="0 0 20 20" aria-hidden="true"><path d="M4 7l6 6 6-6" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/></svg>';
  const batchLink = b => "./explorer.html?batch="+b.lockId;
  const keyOf = peer => esc(peer.key);
  let markets, batches, market, node, batch, active = null, historyList = [];
  let submitting = false, retry = false, timer, epoch = 0, lastRun = null, lastResult = null;

  function choose(slug, slot, lockId) {
    const requested = batches.find(b=>b.lockId === lockId);
    market = markets.find(m=>m.id === (requested?.market || slug)) || markets[0];
    batch = requested || batches.find(b=>b.market === market.id && b.source === "archive");
    node = batch.peers.find(p=>p.id === slot)?.id || batch.node || batch.peers[0].id;
  }
  function syncLocation() {
    const params = new URLSearchParams({market:market.id,node,batch:batch.lockId});
    window.history.replaceState(null,"","?"+params);
  }
  function pick(slug, slot, lockId) {
    choose(slug,slot,lockId);
    lastResult = null;
    syncLocation();
    render();
  }
  function coordinates(i, n) {
    const angle = Math.PI*2*i/n - Math.PI/2;
    return {x:50+40*Math.cos(angle),y:50+39*Math.sin(angle)};
  }
  function network() {
    const centers = batch.peers.map((_,i)=>coordinates(i,batch.nodes));
    const edges = centers.flatMap((a,i)=>centers.slice(i+1).map((b,k)=>{
      const bright = batch.peers[i].id === node || batch.peers[i+k+1].id === node;
      return `<line class="${bright ? "lit" : ""}" x1="${a.x}%" y1="${a.y}%" x2="${b.x}%" y2="${b.y}%"/>`;
    }));
    const seats = batch.peers.map((p,i)=>`<button type="button" class="seat" data-slot="${esc(p.id)}"
      aria-label="选择 ${esc(p.id)}" aria-pressed="${node===p.id}" style="left:${centers[i].x}%;top:${centers[i].y}%"
      ${active?"disabled":""}><i></i>${esc(p.id)}</button>`);
    return `<div class="topology">
      <div class="diagram"><svg width="100%" height="100%" aria-hidden="true">
        <ellipse cx="50%" cy="50%" rx="40%" ry="39%"/>${edges.join("")}
      </svg><div class="pinomark"><img src="./assets/logo.png" width="38" height="38" alt="Pinomarket"></div>
      ${seats.join("")}</div></div>`;
  }
  function marketCard() {
    return `<section class="node-map surface" aria-label="市场验证集">
      <div class="map-head">
        <label class="market-pick">${thumb(market)}<span><small>参与市场</small><b>${esc(market.title)}</b></span>${chevron}
        <select id="validator-market" aria-label="选择参与市场" ${active?"disabled":""}>
          ${markets.map(m=>`<option value="${m.id}" ${m===market?"selected":""}>${esc(m.title)} · ${m.nodes} 个节点</option>`).join("")}
        </select></label>
        <a href="./#ordering/${market.id}">市场回放 ${go}</a>
      </div>
      ${network()}
      <div class="thresholds">
        <div><span>验证节点</span><b>${batch.nodes}</b></div>
        <div><span>受理门槛</span><b>${batch.quorum} <small>/ ${batch.nodes}</small></b></div>
        <div><span>解密门槛</span><b>${batch.threshold} <small>/ ${batch.nodes}</small></b></div>
        <div><span>排序规则</span><b>证书时间优先</b></div>
      </div>
    </section>`;
  }
  function nodeSelect() {
    return `<label class="slot-select"><span>选择节点席位</span>
      <select id="validator-seat" ${active?"disabled":""}>
        ${batch.peers.map(p=>`<option ${node===p.id?"selected":""}>${esc(p.id)}</option>`).join("")}
      </select></label>`;
  }
  function guideLink() {
    return `<a class="operator-guide" href="${guide}" target="_blank" rel="noopener">在不同机器上运行验证节点 ↗</a>`;
  }
  function publicConsole() {
    const target = "http://127.0.0.1:8787/validators.html?market="+market.id+"&node="+node;
    return `<section class="console surface">
      <div class="console-head"><h2>运行验证节点</h2><span class="tag">本机试验</span></div>
      ${nodeSelect()}
      <p class="help">公开站提供已签名的历史记录。启动本地服务后，可以用所选席位参与一次新批次。</p>
      <div class="setup">
        <div>在 <a href="${setup}" target="_blank" rel="noopener">项目目录 ↗</a> 下运行</div>
        <div class="shell"><code>./scripts/showcase.sh</code><button id="copy-start">复制</button></div>
      </div>
      <a class="primary" id="open-local" href="${target}" target="_blank" rel="noopener">打开本地控制台 ↗</a>
      ${guideLink()}
    </section>`;
  }
  function localConsole() {
    const selected = active && active.market===market.id && active.node===node;
    let controls;
    if (selected) {
      controls = `<div class="health">
          <div>节点状态 <b id="node-status"></b></div>
          <div>区块高度 <b id="node-height"></b></div>
          <div>签名公钥 <code>${active.key ? short(active.key) : "生成中"}</code></div>
        </div>
        <p class="help" id="stage-message" role="status"></p>
        <div class="control-row">
          <button class="primary" data-op="run" ${active.stage==="ready"?"":"disabled"}>${active.stage==="ready"?"发起测试批次":stages[active.stage]+"…"}</button>
          <button class="secondary" data-op="stop" ${["stopping","verifying"].includes(active.stage)?"disabled":""}>停止</button>
        </div>`;
    } else if (active) {
      const other = markets.find(m=>m.id===active.market);
      controls = `<p class="help">正在为「${esc(other.short)}」运行 ${esc(active.node)}。本地服务一次运行一个试验网络。</p><button class="primary" id="active-run">回到运行中的节点 ${go}</button>`;
    } else {
      const result = lastResult?.market===market.id && lastResult.node===node ? lastResult : null;
      controls = `<p class="help">在本机启动 ${batch.nodes} 个验证进程，其中 ${esc(node)} 是你跟踪的席位。就绪后可发起一批加密订单，完成后自动关闭节点。</p>
        ${result ? `<div role="status" id="last-result">${result.evidence ?
          `已验证新批次，进程已关闭。 <a href="${batchLink(result.evidence)}">查看批次 ${go}</a>` :
          esc(result.error || "已停止试验，本轮没有生成成交证明。")}</div>` :
        '<p class="operator-note">每次使用新密钥。试验使用测试钱包，不会消耗你的模拟余额。</p>'}
        <button class="primary" data-op="start">${result?"重新启动节点":"启动本地节点"}</button>`;
    }
    return `<section class="console surface">
        <div class="console-head"><h2>节点控制台</h2><span class="tag ${selected ? "ready-tag":""}">${active?stages[active.stage]:"未运行"}</span></div>
        ${nodeSelect()}${controls}${guideLink()}
      </section>`;
  }
  function record() {
    const peer = batch.peers.find(p=>p.id===node);
    const options = batches.filter(b=>b.market===market.id);
    const mine = batch.node===node;
    return `<section class="surface contributions" id="contributions">
      <div class="record-head"><div><h2>${mine ? "我的节点贡献" : "节点贡献记录"}</h2>
      <p>${esc(node)} · Alice 的订单 · 锁定高度 ${batch.lockHeight}</p></div>
      ${options.length>1 ? `<select id="record-select" aria-label="选择已验证批次">${options.map(b=>
        `<option value="${b.lockId}" ${b===batch?"selected":""}>${b.source==="archive"?"公开档案":"本机 "+(b.startedAt?clock(b.startedAt):"重跑")} · ${short(b.lockId)}</option>`).join("")}</select>` :
        `<span class="tag">公开档案 · ${short(batch.lockId)}</span>`}</div>
      <div class="key-row"><span>该批次签名公钥</span> <code>${keyOf(peer)}</code> <button id="copy-key">复制</button></div>
      <div class="duties">${duties.map(([field,title,hint])=>`<div>
        <div><b>${title}</b><span class="role-mark ${peer[field]?"present":""}">${peer[field]?"✓ 有记录":"未记录"}</span></div>
        <p>${hint}</p></div>`).join("")}</div>
      <div class="record-bottom">
        <span>记录限当前批次。同名席位可有不同公钥，未记录不代表节点离线。</span>
        <a href="${batchLink(batch)}">查看批次与签名 ${go}</a>
      </div></section>`;
  }
  function sessionList() {
    if (!local || !historyList.length) return "";
    return `<section class="surface session-list">
      <div class="record-head"><h2>我的运行记录</h2><small>本机服务 · ${historyList.length} 次</small></div>
      ${historyList.map(r=>{
        const m = markets.find(m=>m.id===r.market);
        const peer = r.evidence?.peers.find(p=>p.id===r.node);
        const marks = peer ? duties.filter(([field])=>peer[field]).map(d=>d[1]).join(" · ") : r.error || "未生成证明";
        return `<article><div class="past-market">${thumb(m)}<div><b>${esc(m.short)}</b><p>${esc(r.node)} · ${clock(r.startedAt)}</p></div></div>
          <span class="marks">${esc(marks)}</span>
          <div>${peer ? `<button data-run="${r.id}">查看贡献</button><a href="${batchLink(r.evidence)}">批次 ${go}</a>` : esc(stages[r.stage]||"未完成")}</div></article>`;
      }).join("")}</section>`;
  }
  function render() {
    view.innerHTML = `<div class="val-heading"><div><h1>验证节点</h1>
      <p>选择市场和节点，查验它在订单受理、排序和解密中的贡献。</p></div>
      <a href="./explorer.html?market=${market.id}">浏览本市场批次 ${go}</a></div>
      <div id="val-error" role="alert" hidden></div>
      <div class="val-grid">${marketCard()}${local?localConsole():publicConsole()}</div>
      ${record()}${sessionList()}`;
    updateHealth();
  }
  function updateHealth() {
    if (!$("node-status") || !active) return;
    const ok = active.health?.ok && active.health.node===active.node;
    $("node-status").textContent = ok ? "已连接" : active.stage==="starting" ? "启动中" : "暂无读数";
    $("node-height").textContent = ok ? String(active.health.height) : "—";
    const about = {
      starting:"正在生成测试密钥，等待节点同步。",
      ready:"将提交 Alice 和 Bob 的两笔同价买单，每笔 7 份。",
      admitting:"正在加密和提交订单。",admitted:"已受理，等待本轮登记和批次锁定。",
      locked:"顺序已锁定，等待解密和执行。",verifying:"正在核验两笔订单的签名证明。",
      stopping:"正在关闭本次试验进程。"
    };
    const expiry = active.stage==="ready" && active.expiresAt ? " 等待至 "+new Date(active.expiresAt).toLocaleTimeString("zh-CN",{hour12:false})+" 后自动关闭。" : "";
    $("stage-message").textContent = (about[active.stage]||"")+expiry;
  }
  function fail(error) {
    if (!$("val-error")) view.innerHTML='<p class="network-loading" id="val-error" role="alert"></p>';
    $("val-error").hidden=false;
    $("val-error").textContent=error.message;
  }
  function schedule() {
    clearTimeout(timer);
    if (local) timer = setTimeout(poll,active?1500:9000);
  }
  async function poll(initial=false) {
    if (submitting) return;
    const current=++epoch;
    try {
      const state = await request("./api/validators");
      if (current!==epoch) return;
      let repaint = initial || retry || active?.id!==state.active?.id || active?.stage!==state.active?.stage ||
        historyList[0]?.id!==state.history[0]?.id || historyList.length!==state.history.length;
      retry=false;
      active = state.active;
      historyList = state.history;
      const verified = new Set(historyList.filter(r=>r.evidence).map(r=>r.id));
      const isAvailable = b=>!b.node || verified.has(b.runId);
      const removed = batches.some(b=>!isAvailable(b));
      if (removed) {
        batches=batches.filter(isAvailable);
        if (!isAvailable(batch)) {
          choose(market.id,node);
          syncLocation();
        }
        lastResult=null;
        repaint=true;
      }
      if (active) lastRun = active.id;
      for (const run of [...historyList].reverse()) {
        if (!run.evidence || batches.some(b=>b.runId===run.id)) continue;
        const m = markets.find(x=>x.id===run.market);
        batches.unshift(Pino.makeBatch(m,run.evidence,run));
        repaint=true;
      }
      if (lastRun && !active) {
        lastResult=historyList.find(r=>r.id===lastRun);
        lastRun=null;
        if (lastResult?.evidence && market.id===lastResult.market && node===lastResult.node) {
          choose(market.id,node,lastResult.evidence.lockId);
          syncLocation();
        }
        repaint=true;
      }
      if (initial && active && !location.search) choose(active.market,active.node);
      if (repaint) render();
      else updateHealth();
      if (removed) fail(new Error("部分本地记录已移除或未通过复核，已从可选批次中隐藏。"));
    } catch (error) {
      if (current===epoch) {
        retry=true;
        if ($("node-status")) {
          $("node-status").textContent="连接中断";
          $("node-height").textContent="—";
        }
        fail(error);
      }
    }
    finally { if (current===epoch) schedule(); }
  }
  async function control(action) {
    if (!local || submitting) return;
    const args = action==="start"?{market:market.id,node}:{id:active?.id};
    submitting=true;
    clearTimeout(timer);
    epoch++;
    view.querySelectorAll("button[data-op],.seat,select").forEach(el=>el.disabled=true);
    let error;
    try {
      const state = await request("./api/validators/"+action,args);
      lastRun=state.id;
      lastResult=null;
    } catch (e) { error=e; }
    submitting=false;
    await poll(true);
    if (error) fail(error);
  }
  view.addEventListener("change",event=>{
    if (submitting) return;
    const el=event.target;
    if(el.id==="validator-market") pick(el.value,node);
    if(el.id==="validator-seat") pick(market.id,el.value,batch.lockId);
    if(el.id==="record-select") pick(market.id,node,el.value);
    $(el.id)?.focus({preventScroll:true});
  });
  view.addEventListener("click",async event=>{
    const btn=event.target.closest("button");
    if(!btn || submitting) return;
    if(btn.dataset.op) return control(btn.dataset.op);
    if(btn.dataset.slot) {
      pick(market.id,btn.dataset.slot,batch.lockId);
      view.querySelector('.seat[aria-pressed="true"]').focus({preventScroll:true});
    }
    if(btn.id==="active-run") pick(active.market,active.node);
    if(btn.dataset.run) {
      const b=batches.find(b=>b.runId===btn.dataset.run);
      pick(b.market,b.node,b.lockId);
      $("contributions").scrollIntoView({block:"center"});
    }
    if(btn.id==="copy-key" || btn.id==="copy-start") {
      const text=btn.id==="copy-key"?batch.peers.find(p=>p.id===node).key:"./scripts/showcase.sh";
      btn.textContent=await Pino.copy(text)?"已复制":"请手动复制";
      setTimeout(()=>btn.textContent="复制",2000);
    }
  });
  async function start() {
    ({markets,batches}=await Pino.data());
    const q=new URLSearchParams(location.search);
    if (q.has("batch") && !batches.some(b=>b.lockId===q.get("batch"))) {
      view.innerHTML='<div class="network-loading" role="alert">未找到指定批次。请在运行该批次的服务中打开链接，或<a href="./explorer.html">查找其他批次 →</a></div>';
      return;
    }
    choose(q.get("market"),q.get("node"),q.get("batch"));
    if(local) {
      await poll(true);
      window.addEventListener("focus",()=>poll());
    } else render();
  }
  start().catch(fail);
})();
